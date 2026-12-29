package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	maxWSMessageBytes = 4 * 1024 * 1024 // 4 MiB max per WebSocket message
	wsPongWait        = 45 * time.Second
	wsPingPeriod      = 20 * time.Second
)

// Config configures the Central Coordination Server.
type Config struct {
	ListenAddr     string
	AuthToken      string // Optional shared bearer/workspace secret; empty = public multi-tenant mode
	AllowCodeSync  bool   // Default false: Zero-Code / Metadata-Only mode (never stores or relays source code)
	DefaultTTL     time.Duration
	SweepInterval  time.Duration
	MaxConnections int
	Logger         *log.Logger
}

type clientConn struct {
	ws          *websocket.Conn
	writeMu     sync.Mutex
	nodeID      string
	workspaceID string
	authed      bool
}

func (c *clientConn) sendEnvelope(env protocol.Envelope) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return c.ws.WriteJSON(env)
}

func (c *clientConn) sendPing() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return c.ws.WriteMessage(websocket.PingMessage, nil)
}

// Server is the Central Coordination Server that manages distributed symbol locks,
// causal ordering, authentication, metrics, and real-time patch relay across machines.
type Server struct {
	cfg      Config
	locks    *LockManager
	logger   *log.Logger
	upgrader websocket.Upgrader

	mu         sync.RWMutex
	clients    map[string]map[string]*clientConn // workspaceID -> nodeID -> clientConn
	totalConns int
	boundAddr  string

	httpServer *http.Server
}

// New creates a new Central Coordination Server.
func New(cfg Config) *Server {
	if cfg.ListenAddr == "" {
		cfg.ListenAddr = ":8765"
	}
	if cfg.DefaultTTL <= 0 {
		cfg.DefaultTTL = DefaultLockTTL
	}
	if cfg.SweepInterval <= 0 {
		cfg.SweepInterval = 2 * time.Second
	}
	if cfg.MaxConnections <= 0 {
		cfg.MaxConnections = 10000
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.Default()
	}

	lm := NewLockManager(cfg.DefaultTTL)
	lm.SetAllowCodeSync(cfg.AllowCodeSync)

	s := &Server{
		cfg:     cfg,
		locks:   lm,
		logger:  logger,
		clients: make(map[string]map[string]*clientConn),
		upgrader: websocket.Upgrader{
			ReadBufferSize:  8192,
			WriteBufferSize: 8192,
			CheckOrigin:     func(r *http.Request) bool { return true },
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleDashboard)
	mux.HandleFunc("/ws", s.handleWebSocket)
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/metrics", s.handleMetrics)
	mux.HandleFunc("/api/v1/overview", s.handleOverviewAPI)
	mux.HandleFunc("/api/v1/workspaces/", s.handleWorkspaceAPI)

	s.httpServer = &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// Start binds the TCP listener and begins serving until ctx is cancelled.
func (s *Server) Start(ctx context.Context) error {
	ln, err := net.Listen("tcp", s.cfg.ListenAddr)
	if err != nil {
		return err
	}
	addr := ln.Addr().String()
	s.mu.Lock()
	s.boundAddr = addr
	s.mu.Unlock()

	authMode := "open (no --token)"
	if s.cfg.AuthToken != "" {
		authMode = "token-protected"
	}
	mode := "zero-code (metadata-only)"
	if s.cfg.AllowCodeSync {
		mode = "code-sync enabled"
	}
	s.logger.Printf("agentsync server listening on %s (ws://%s/ws, dashboard http://%s/, auth=%s, mode=%s)",
		addr, addr, addr, authMode, mode)

	go s.sweepLoop(ctx)

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.httpServer.Shutdown(shutdownCtx)
	}()

	err = s.httpServer.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Addr returns the bound listener address (useful when ListenAddr is ":0" in tests).
func (s *Server) Addr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.boundAddr == "" {
		return s.cfg.ListenAddr
	}
	return s.boundAddr
}

func (s *Server) checkToken(provided string) bool {
	if s.cfg.AuthToken == "" {
		return true
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(s.cfg.AuthToken)) == 1
}

func extractRequestToken(r *http.Request) string {
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return strings.TrimSpace(r.URL.Query().Get("token"))
}

func (s *Server) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			expiredByWs := s.locks.SweepExpired(now.UTC())
			for wsID, events := range expiredByWs {
				for _, ev := range events {
					s.logger.Printf("[server] lock expired: ws=%s key=%s owner=%s", wsID, ev.Lock.Key, ev.Lock.Developer)
					env, err := protocol.NewEnvelope(protocol.MsgLockEvent, "", wsID, "server", ev.Lock.Clock, ev)
					if err == nil {
						s.broadcast(wsID, "", env)
					}
				}
			}
		}
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "ok",
		"metrics": s.locks.Metrics(),
		"time":    time.Now().UTC(),
	})
}

func (s *Server) handleMetrics(w http.ResponseWriter, _ *http.Request) {
	m := s.locks.Metrics()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	fmt.Fprintf(w, "# TYPE agentsync_active_workspaces gauge\nagentsync_active_workspaces %d\n", m.ActiveWorkspaces)
	fmt.Fprintf(w, "# TYPE agentsync_active_peers gauge\nagentsync_active_peers %d\n", m.ActivePeers)
	fmt.Fprintf(w, "# TYPE agentsync_active_locks gauge\nagentsync_active_locks %d\n", m.ActiveLocks)
	fmt.Fprintf(w, "# TYPE agentsync_locks_granted_total counter\nagentsync_locks_granted_total %d\n", m.LocksGranted)
	fmt.Fprintf(w, "# TYPE agentsync_locks_denied_total counter\nagentsync_locks_denied_total %d\n", m.LocksDenied)
	fmt.Fprintf(w, "# TYPE agentsync_locks_expired_total counter\nagentsync_locks_expired_total %d\n", m.LocksExpired)
	fmt.Fprintf(w, "# TYPE agentsync_patches_relayed_total counter\nagentsync_patches_relayed_total %d\n", m.PatchesRelayed)
}

func (s *Server) handleOverviewAPI(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(extractRequestToken(r)) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	wsFilter := strings.TrimSpace(r.URL.Query().Get("workspace"))
	var workspaces []WorkspaceSummary
	if s.cfg.AuthToken != "" {
		// Private token-protected server: show all workspaces (or filtered).
		for _, ws := range s.locks.Overview() {
			if wsFilter == "" || ws.WorkspaceID == wsFilter {
				workspaces = append(workspaces, ws)
			}
		}
	} else if wsFilter != "" {
		// Public multi-tenant server: only reveal a specific workspace if caller knows its opaque workspace ID.
		for _, ws := range s.locks.Overview() {
			if ws.WorkspaceID == wsFilter {
				workspaces = append(workspaces, ws)
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"mode":       map[bool]string{true: "code-sync", false: "zero-code"}[s.cfg.AllowCodeSync],
		"metrics":    s.locks.Metrics(),
		"workspaces": workspaces,
		"time":       time.Now().UTC(),
	})
}

func (s *Server) handleWorkspaceAPI(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(extractRequestToken(r)) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	trimmed := strings.TrimPrefix(r.URL.Path, "/api/v1/workspaces/")
	parts := strings.Split(strings.Trim(trimmed, "/"), "/")
	if len(parts) != 2 || parts[1] != "pulse" {
		http.NotFound(w, r)
		return
	}
	pulse := s.locks.Pulse(parts[0])
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(pulse)
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	tooMany := s.totalConns >= s.cfg.MaxConnections
	s.mu.RUnlock()
	if tooMany {
		http.Error(w, "server connection limit reached", http.StatusServiceUnavailable)
		return
	}

	headerAuthed := s.checkToken(extractRequestToken(r))

	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.logger.Printf("[server] websocket upgrade failed: %v", err)
		return
	}

	ws.SetReadLimit(maxWSMessageBytes)
	_ = ws.SetReadDeadline(time.Now().Add(wsPongWait))
	ws.SetPongHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(wsPongWait))
		return nil
	})

	s.mu.Lock()
	s.totalConns++
	s.mu.Unlock()

	conn := &clientConn{ws: ws, authed: headerAuthed}
	done := make(chan struct{})
	defer func() {
		close(done)
		s.disconnectClient(conn)
	}()

	// Periodic ping keepalive to detect dead peers (e.g. sleeping laptops).
	go func() {
		ticker := time.NewTicker(wsPingPeriod)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := conn.sendPing(); err != nil {
					_ = ws.Close()
					return
				}
			}
		}
	}()

	for {
		var env protocol.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
				s.logger.Printf("[server] read closed for node=%s: %v", conn.nodeID, err)
			}
			return
		}
		_ = ws.SetReadDeadline(time.Now().Add(wsPongWait))
		if !s.handleEnvelope(conn, env) {
			return
		}
	}
}

func (s *Server) handleEnvelope(conn *clientConn, env protocol.Envelope) bool {
	if env.Type == protocol.MsgRegister {
		var req protocol.RegisterRequest
		if err := env.DecodePayload(&req); err != nil {
			s.sendError(conn, env.RequestID, "invalid_payload", err.Error())
			return true
		}
		if !conn.authed && !s.checkToken(req.AuthToken) {
			s.sendError(conn, env.RequestID, "unauthorized", "invalid or missing auth token")
			return false
		}
		conn.authed = true
		if req.NodeID == "" {
			req.NodeID = env.NodeID
		}
		if req.WorkspaceID == "" {
			req.WorkspaceID = env.WorkspaceID
		}
		if req.WorkspaceID == "" {
			req.WorkspaceID = "default"
		}
		resp := s.locks.RegisterPeer(req, env.Clock)
		conn.nodeID = req.NodeID
		conn.workspaceID = resp.WorkspaceID
		s.registerClient(conn)

		ack, err := protocol.NewEnvelope(protocol.MsgRegisterAck, env.RequestID, resp.WorkspaceID, "server", resp.Clock, resp)
		if err == nil {
			_ = conn.sendEnvelope(ack)
		}
		s.logger.Printf("[server] peer connected: ws=%s node=%s dev=%s agent=%s branch=%s",
			resp.WorkspaceID, req.NodeID, req.Developer, req.Agent, req.GitBranch)
		return true
	}

	if !conn.authed || conn.nodeID == "" {
		s.sendError(conn, env.RequestID, "unregistered", "must send register message first")
		return false
	}

	switch env.Type {
	case protocol.MsgHeartbeat:
		clock := s.locks.Heartbeat(conn.workspaceID, conn.nodeID, env.Clock)
		ack, err := protocol.NewEnvelope(protocol.MsgHeartbeatAck, env.RequestID, conn.workspaceID, "server", clock, map[string]bool{"ok": true})
		if err == nil {
			_ = conn.sendEnvelope(ack)
		}

	case protocol.MsgAcquireLock:
		var req protocol.AcquireLockRequest
		if err := env.DecodePayload(&req); err != nil {
			s.sendError(conn, env.RequestID, "invalid_payload", err.Error())
			return true
		}
		resp, lockEv := s.locks.AcquireLock(conn.workspaceID, conn.nodeID, req, env.Clock)
		var clock protocol.VectorClock
		if resp.Lock != nil {
			clock = resp.Lock.Clock
		}
		reply, err := protocol.NewEnvelope(protocol.MsgAcquireLockResp, env.RequestID, conn.workspaceID, "server", clock, resp)
		if err == nil {
			_ = conn.sendEnvelope(reply)
		}
		if lockEv != nil {
			bcast, err := protocol.NewEnvelope(protocol.MsgLockEvent, "", conn.workspaceID, "server", lockEv.Lock.Clock, lockEv)
			if err == nil {
				s.broadcast(conn.workspaceID, conn.nodeID, bcast)
			}
		}

	case protocol.MsgReleaseLock:
		var req protocol.ReleaseLockRequest
		if err := env.DecodePayload(&req); err != nil {
			s.sendError(conn, env.RequestID, "invalid_payload", err.Error())
			return true
		}
		resp, lockEv, patch := s.locks.ReleaseLock(conn.workspaceID, conn.nodeID, req, env.Clock)
		var clock protocol.VectorClock
		if patch != nil {
			clock = patch.Clock
		}
		reply, err := protocol.NewEnvelope(protocol.MsgReleaseLockResp, env.RequestID, conn.workspaceID, "server", clock, resp)
		if err == nil {
			_ = conn.sendEnvelope(reply)
		}
		if lockEv != nil {
			evEnv, err := protocol.NewEnvelope(protocol.MsgLockEvent, "", conn.workspaceID, "server", lockEv.Lock.Clock, lockEv)
			if err == nil {
				s.broadcast(conn.workspaceID, conn.nodeID, evEnv)
			}
		}
		if patch != nil {
			pEnv, err := protocol.NewEnvelope(protocol.MsgPatchBroadcast, "", conn.workspaceID, conn.nodeID, patch.Clock, patch)
			if err == nil {
				s.broadcast(conn.workspaceID, conn.nodeID, pEnv)
			}
		}

	case protocol.MsgForceUnlock:
		var req protocol.ForceUnlockRequest
		_ = env.DecodePayload(&req)
		resp, events := s.locks.ForceUnlock(conn.workspaceID, conn.nodeID, req)
		reply, err := protocol.NewEnvelope(protocol.MsgForceUnlockResp, env.RequestID, conn.workspaceID, "server", nil, resp)
		if err == nil {
			_ = conn.sendEnvelope(reply)
		}
		for _, ev := range events {
			evEnv, err := protocol.NewEnvelope(protocol.MsgLockEvent, "", conn.workspaceID, "server", ev.Lock.Clock, ev)
			if err == nil {
				s.broadcast(conn.workspaceID, conn.nodeID, evEnv)
			}
		}

	case protocol.MsgPatchBroadcast:
		var patch protocol.PatchRecord
		if err := env.DecodePayload(&patch); err != nil {
			s.sendError(conn, env.RequestID, "invalid_payload", err.Error())
			return true
		}
		if patch.OwnerNodeID == "" {
			patch.OwnerNodeID = conn.nodeID
		}
		saved, err := s.locks.RecordPatch(conn.workspaceID, patch)
		if err != nil {
			s.sendError(conn, env.RequestID, "invalid_path", err.Error())
			return true
		}
		pEnv, err := protocol.NewEnvelope(protocol.MsgPatchBroadcast, "", conn.workspaceID, conn.nodeID, saved.Clock, saved)
		if err == nil {
			s.broadcast(conn.workspaceID, conn.nodeID, pEnv)
		}

	case protocol.MsgPulseReq:
		pulse := s.locks.Pulse(conn.workspaceID)
		reply, err := protocol.NewEnvelope(protocol.MsgPulseResp, env.RequestID, conn.workspaceID, "server", pulse.Clock, pulse)
		if err == nil {
			_ = conn.sendEnvelope(reply)
		}

	case protocol.MsgPeerContextReq:
		var req protocol.PeerContextRequest
		if err := env.DecodePayload(&req); err != nil {
			s.sendError(conn, env.RequestID, "invalid_payload", err.Error())
			return true
		}
		ctxResp := s.locks.PeerContext(conn.workspaceID, req.FilePath, req.Limit)
		reply, err := protocol.NewEnvelope(protocol.MsgPeerContextResp, env.RequestID, conn.workspaceID, "server", nil, ctxResp)
		if err == nil {
			_ = conn.sendEnvelope(reply)
		}

	default:
		s.sendError(conn, env.RequestID, "unknown_message", "unsupported message type: "+string(env.Type))
	}
	return true
}

func (s *Server) registerClient(conn *clientConn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clients[conn.workspaceID] == nil {
		s.clients[conn.workspaceID] = make(map[string]*clientConn)
	}
	s.clients[conn.workspaceID][conn.nodeID] = conn
}

func (s *Server) disconnectClient(conn *clientConn) {
	_ = conn.ws.Close()
	s.mu.Lock()
	if s.totalConns > 0 {
		s.totalConns--
	}
	if conn.workspaceID != "" && conn.nodeID != "" {
		if group, ok := s.clients[conn.workspaceID]; ok {
			if group[conn.nodeID] == conn {
				delete(group, conn.nodeID)
			}
			if len(group) == 0 {
				delete(s.clients, conn.workspaceID)
			}
		}
	}
	s.mu.Unlock()

	if conn.workspaceID == "" || conn.nodeID == "" {
		return
	}
	events := s.locks.UnregisterPeer(conn.workspaceID, conn.nodeID)
	for _, ev := range events {
		env, err := protocol.NewEnvelope(protocol.MsgLockEvent, "", conn.workspaceID, "server", ev.Lock.Clock, ev)
		if err == nil {
			s.broadcast(conn.workspaceID, conn.nodeID, env)
		}
	}
	s.logger.Printf("[server] peer disconnected: ws=%s node=%s (released %d locks)", conn.workspaceID, conn.nodeID, len(events))
}

func (s *Server) broadcast(workspaceID, exceptNodeID string, env protocol.Envelope) {
	s.mu.RLock()
	group := s.clients[workspaceID]
	targets := make([]*clientConn, 0, len(group))
	for nodeID, c := range group {
		if nodeID != exceptNodeID {
			targets = append(targets, c)
		}
	}
	s.mu.RUnlock()

	for _, c := range targets {
		_ = c.sendEnvelope(env)
	}
}

func (s *Server) sendError(conn *clientConn, reqID, code, msg string) {
	env, err := protocol.NewEnvelope(protocol.MsgError, reqID, conn.workspaceID, "server", nil, protocol.ErrorPayload{
		Code:    code,
		Message: msg,
	})
	if err == nil {
		_ = conn.sendEnvelope(env)
	}
}
