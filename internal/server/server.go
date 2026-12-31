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
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	maxWSMessageBytes = 4 << 20  // largest message from a registered daemon
	maxRegisterBytes  = 64 << 10 // largest message before registration
	registerTimeout   = 10 * time.Second
	wsPongWait        = 45 * time.Second
	wsPingPeriod      = 20 * time.Second
	wsWriteWait       = 15 * time.Second

	// A client that falls this far behind is disconnected. It loses nothing: on reconnect the
	// room's change log is replayed from the last change it saw.
	maxQueuedMessages = 4096

	// Sustained and burst message rate per connection. Faster clients are slowed down by not
	// reading from their socket, so nothing is dropped.
	messagesPerSecond = 100
	messageBurst      = 400
)

// maxQueuedBytes belongs to maxQueuedMessages; tests lower it.
var maxQueuedBytes = 48 << 20

// Config configures the Central Coordination Server.
type Config struct {
	ListenAddr     string
	AuthToken      string // Optional shared bearer/workspace secret; empty = public multi-tenant mode
	AllowCodeSync  bool   // Default false: plaintext code is stripped; only encrypted payloads are relayed
	DefaultTTL     time.Duration
	SweepInterval  time.Duration
	MaxConnections int
	MaxConnsPerIP  int    // For clients without the token; 0 = no limit
	ClientIPHeader string // Set by a trusted proxy in front, e.g. X-Forwarded-For
	HistoryBytes   int    // Memory budget for all rooms' replay logs together; 0 = default
	Version        string
	Logger         *log.Logger
}

// hub is the set of live connections in one room. Holding mu while changing room state and
// queueing the resulting messages guarantees that every member sees them in the same order.
type hub struct {
	mu      sync.Mutex
	clients map[string]*clientConn // by node ID
	refs    int                    // guarded by Server.mu

	activity activityBoard // has its own lock
}

// clientConn is one WebSocket connection. Only writeLoop writes to ws; everyone else queues,
// so a slow client can never hold up the rest of its room.
type clientConn struct {
	ws          *websocket.Conn
	hub         *hub
	nodeID      string
	workspaceID string
	authed      bool

	outMu    sync.Mutex
	out      [][]byte
	outBytes int
	closing  bool
	closeMsg []byte
	wake     chan struct{}
}

// queue schedules an encoded message for sending. The slice is shared between recipients and
// must not be modified.
func (c *clientConn) queue(msg []byte) (overflow bool) {
	c.outMu.Lock()
	defer c.outMu.Unlock()
	if c.closing {
		return false
	}
	if len(c.out) >= maxQueuedMessages || c.outBytes+len(msg) > maxQueuedBytes {
		c.out, c.outBytes = nil, 0
		c.closing = true
		c.closeMsg = websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "too slow; reconnect to resume")
		overflow = true
	} else {
		c.out = append(c.out, msg)
		c.outBytes += len(msg)
	}
	c.signal()
	return overflow
}

// close asks writeLoop to send what is queued, then a close frame, and to stop.
func (c *clientConn) close(code int, reason string) {
	c.outMu.Lock()
	defer c.outMu.Unlock()
	if !c.closing {
		c.closing = true
		c.closeMsg = websocket.FormatCloseMessage(code, reason)
	}
	c.signal()
}

func (c *clientConn) signal() {
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *clientConn) writeLoop(done <-chan struct{}) {
	defer c.ws.Close()
	ping := time.NewTicker(wsPingPeriod)
	defer ping.Stop()
	for {
		select {
		case <-done:
			return
		case <-ping.C:
			if c.ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(wsWriteWait)) != nil {
				return
			}
		case <-c.wake:
			for {
				c.outMu.Lock()
				batch, closing, closeMsg := c.out, c.closing, c.closeMsg
				c.out, c.outBytes = nil, 0
				c.outMu.Unlock()
				for _, msg := range batch {
					_ = c.ws.SetWriteDeadline(time.Now().Add(wsWriteWait))
					if c.ws.WriteMessage(websocket.TextMessage, msg) != nil {
						return
					}
				}
				if closing {
					_ = c.ws.WriteControl(websocket.CloseMessage, closeMsg, time.Now().Add(time.Second))
					return
				}
				if len(batch) == 0 {
					break
				}
			}
		}
	}
}

// Server is the Central Coordination Server that manages distributed symbol locks,
// change ordering, authentication, metrics, and real-time patch relay across machines.
type Server struct {
	cfg      Config
	locks    *LockManager
	logger   *log.Logger
	upgrader websocket.Upgrader

	mu        sync.RWMutex
	hubs      map[string]*hub // by workspace ID
	conns     map[*clientConn]struct{}
	boundAddr string

	slowDisconnects atomic.Uint64
	rejectedConns   atomic.Uint64
	ipLimit         *ipLimiter // nil = no limit
	proxyHint       sync.Once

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
	if cfg.HistoryBytes > 0 {
		lm.SetHistoryBudget(cfg.HistoryBytes)
	}

	s := &Server{
		cfg:    cfg,
		locks:  lm,
		logger: logger,
		hubs:   make(map[string]*hub),
		conns:  make(map[*clientConn]struct{}),
		// The default CheckOrigin applies: daemons send no Origin header, and web pages from
		// other sites are refused.
		upgrader: websocket.Upgrader{
			ReadBufferSize:   4096,
			WriteBufferSize:  4096,
			WriteBufferPool:  &sync.Pool{},
			HandshakeTimeout: 10 * time.Second,
		},
	}

	if cfg.MaxConnsPerIP > 0 {
		s.ipLimit = newIPLimiter(cfg.MaxConnsPerIP)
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
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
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
	mode := "encrypted payloads only"
	if s.cfg.AllowCodeSync {
		mode = "plaintext code-sync allowed"
	}
	s.logger.Printf("agentsync server listening on %s (ws://%s/ws, dashboard http://%s/, auth=%s, mode=%s)",
		addr, addr, addr, authMode, mode)

	go s.sweepLoop(ctx)

	stopped := make(chan struct{})
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		defer close(stopped)
		_ = s.httpServer.Shutdown(shutdownCtx)
		// Shutdown does not know about upgraded connections; tell daemons to reconnect.
		s.eachConn(func(c *clientConn) { c.close(websocket.CloseServiceRestart, "server restarting") })
		for s.connCount() > 0 && shutdownCtx.Err() == nil {
			time.Sleep(20 * time.Millisecond)
		}
		s.eachConn(func(c *clientConn) { _ = c.ws.Close() })
	}()

	err = s.httpServer.Serve(ln)
	if err == http.ErrServerClosed {
		<-stopped
		return nil
	}
	return err
}

func (s *Server) connCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.conns)
}

func (s *Server) eachConn(f func(*clientConn)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for c := range s.conns {
		f(c)
	}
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
	return ""
}

func (s *Server) sweepLoop(ctx context.Context) {
	ticker := time.NewTicker(s.cfg.SweepInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if s.ipLimit != nil {
				s.ipLimit.sweep(now)
			}
			expiredByWs := s.locks.SweepExpired(now.UTC())
			for wsID, events := range expiredByWs {
				s.mu.RLock()
				h := s.hubs[wsID]
				s.mu.RUnlock()
				if h == nil {
					continue
				}
				h.mu.Lock()
				for _, ev := range events {
					s.broadcastLocked(h, wsID, "", "server", protocol.MsgLockEvent, ev.Lock.Clock, ev)
				}
				h.mu.Unlock()
			}
		}
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "ok",
		"version": s.cfg.Version,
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
	fmt.Fprintf(w, "# TYPE agentsync_connections gauge\nagentsync_connections %d\n", s.connCount())
	fmt.Fprintf(w, "# TYPE agentsync_history_bytes gauge\nagentsync_history_bytes %d\n", m.HistoryBytes)
	fmt.Fprintf(w, "# TYPE agentsync_slow_client_disconnects_total counter\nagentsync_slow_client_disconnects_total %d\n", s.slowDisconnects.Load())
	fmt.Fprintf(w, "# TYPE agentsync_rejected_connections_total counter\nagentsync_rejected_connections_total %d\n", s.rejectedConns.Load())
}

func (s *Server) handleOverviewAPI(w http.ResponseWriter, r *http.Request) {
	if !s.checkToken(extractRequestToken(r)) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	wsFilter := strings.TrimSpace(r.URL.Query().Get("workspace"))
	// A server without a token is shared by strangers: only show a room to somebody who
	// already knows its ID.
	workspaces := []WorkspaceSummary{}
	if s.cfg.AuthToken != "" || wsFilter != "" {
		workspaces = s.locks.Overview(wsFilter)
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
	// Workspace IDs contain slashes when the git branch does ("room-1234@feat/login").
	wsID, ok := strings.CutSuffix(trimmed, "/pulse")
	if !ok || wsID == "" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.locks.Pulse(wsID))
}

func (s *Server) handleWebSocket(w http.ResponseWriter, r *http.Request) {
	conn := &clientConn{wake: make(chan struct{}, 1), authed: s.checkToken(extractRequestToken(r))}
	s.mu.Lock()
	full := len(s.conns) >= s.cfg.MaxConnections
	s.mu.Unlock()
	if full {
		s.rejectedConns.Add(1)
		http.Error(w, "server connection limit reached", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Authorization") != "" && !conn.authed {
		s.rejectedConns.Add(1)
		http.Error(w, "invalid auth token", http.StatusUnauthorized)
		return
	}

	// Whoever knows the token belongs to the team, and a team may share one office address.
	if s.ipLimit != nil && (s.cfg.AuthToken == "" || !conn.authed) {
		if from, known := clientNetwork(r, s.cfg.ClientIPHeader); known {
			release, ok := s.ipLimit.admit(from, time.Now())
			if !ok {
				s.rejectedConns.Add(1)
				http.Error(w, "too many connections from your network", http.StatusTooManyRequests)
				return
			}
			defer release()
		} else if r.Header.Get("X-Forwarded-For") != "" {
			s.proxyHint.Do(func() {
				s.logger.Printf("requests come through a proxy; set --client-ip-header to limit connections per address")
			})
		}
	}

	ws, err := s.upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.rejectedConns.Add(1)
		return // Upgrade has already replied
	}
	conn.ws = ws

	s.mu.Lock()
	if len(s.conns) >= s.cfg.MaxConnections {
		s.mu.Unlock()
		s.rejectedConns.Add(1)
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseTryAgainLater, "server connection limit reached"), time.Now().Add(time.Second))
		_ = ws.Close()
		return
	}
	s.conns[conn] = struct{}{}
	s.mu.Unlock()

	// Until it registers, a connection gets little time and little memory.
	ws.SetReadLimit(maxRegisterBytes)
	_ = ws.SetReadDeadline(time.Now().Add(registerTimeout))
	ws.SetPongHandler(func(string) error {
		if conn.nodeID != "" {
			return ws.SetReadDeadline(time.Now().Add(wsPongWait))
		}
		return nil
	})

	done := make(chan struct{})
	writerDone := make(chan struct{})
	go func() { defer close(writerDone); conn.writeLoop(done) }()
	graceful := false
	defer func() {
		close(done)
		<-writerDone
		s.disconnectClient(conn, graceful)
	}()

	tokens, last := float64(messageBurst), time.Now()
	for {
		var env protocol.Envelope
		if err := ws.ReadJSON(&env); err != nil {
			graceful = websocket.IsCloseError(err, websocket.CloseNormalClosure)
			return
		}
		now := time.Now()
		tokens = min(messageBurst, tokens+now.Sub(last).Seconds()*messagesPerSecond) - 1
		last = now
		if tokens < 0 {
			time.Sleep(time.Duration(-tokens / messagesPerSecond * float64(time.Second)))
		}
		if !s.handleEnvelope(conn, env) {
			conn.close(websocket.ClosePolicyViolation, "registration failed")
			<-writerDone
			return
		}
		_ = ws.SetReadDeadline(time.Now().Add(wsPongWait))
	}
}

// handleEnvelope processes one message. It returns false if the connection must be closed.
func (s *Server) handleEnvelope(conn *clientConn, env protocol.Envelope) bool {
	if env.Type == protocol.MsgRegister {
		return s.handleRegister(conn, env)
	}
	if conn.nodeID == "" {
		s.sendError(conn, env.RequestID, "unregistered", "must send register message first")
		return false
	}

	h, ws, node := conn.hub, conn.workspaceID, conn.nodeID
	invalid := func(err error) bool {
		s.sendError(conn, env.RequestID, "invalid_payload", err.Error())
		return true
	}

	switch env.Type {
	case protocol.MsgHeartbeat:
		clock := s.locks.Heartbeat(ws, node, env.Clock)
		s.reply(conn, protocol.MsgHeartbeatAck, env.RequestID, clock, map[string]bool{"ok": true})

	case protocol.MsgAcquireLock:
		var req protocol.AcquireLockRequest
		if err := env.DecodePayload(&req); err != nil {
			return invalid(err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		resp, ev := s.locks.AcquireLock(ws, node, req, env.Clock)
		s.reply(conn, protocol.MsgAcquireLockResp, env.RequestID, nil, resp)
		if ev != nil {
			s.broadcastLocked(h, ws, node, "server", protocol.MsgLockEvent, ev.Lock.Clock, ev)
		}

	case protocol.MsgReleaseLock:
		var req protocol.ReleaseLockRequest
		if err := env.DecodePayload(&req); err != nil {
			return invalid(err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		resp, ev, patch := s.locks.ReleaseLock(ws, node, req, env.Clock)
		s.reply(conn, protocol.MsgReleaseLockResp, env.RequestID, nil, resp)
		if ev != nil {
			s.broadcastLocked(h, ws, node, "server", protocol.MsgLockEvent, ev.Lock.Clock, ev)
		}
		if patch != nil {
			s.broadcastLocked(h, ws, node, node, protocol.MsgPatchBroadcast, patch.Clock, patch)
		}

	case protocol.MsgForceUnlock:
		var req protocol.ForceUnlockRequest
		if err := env.DecodePayload(&req); err != nil {
			return invalid(err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		resp, events := s.locks.ForceUnlock(ws, node, req)
		s.reply(conn, protocol.MsgForceUnlockResp, env.RequestID, nil, resp)
		for _, ev := range events {
			s.broadcastLocked(h, ws, node, "server", protocol.MsgLockEvent, ev.Lock.Clock, ev)
		}

	case protocol.MsgPatchBroadcast:
		var patch protocol.PatchRecord
		if err := env.DecodePayload(&patch); err != nil {
			return invalid(err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		saved, isNew, err := s.locks.RecordPatch(ws, node, patch)
		if err != nil {
			s.sendError(conn, env.RequestID, "invalid_path", err.Error())
			return true
		}
		if env.RequestID != "" {
			s.reply(conn, protocol.MsgPatchAck, env.RequestID, nil, protocol.PatchAck{ID: saved.ID, Seq: saved.Seq})
		}
		if isNew {
			s.broadcastLocked(h, ws, node, node, protocol.MsgPatchBroadcast, saved.Clock, saved)
		}

	case protocol.MsgActivity:
		var up protocol.ActivityUpdate
		if err := env.DecodePayload(&up); err != nil {
			return invalid(err)
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.clients[node] != conn {
			return false // replaced: the newer connection speaks for this machine
		}
		if err := h.activity.set(node, up.Payload, time.Now()); err != nil {
			return invalid(err)
		}

	case protocol.MsgActivityReq:
		var req protocol.ActivityRequest
		if err := env.DecodePayload(&req); err != nil {
			return invalid(err)
		}
		s.reply(conn, protocol.MsgActivityResp, env.RequestID, nil, h.activity.since(req.Since, node, time.Now()))

	case protocol.MsgPulseReq:
		pulse := s.locks.Pulse(ws)
		s.reply(conn, protocol.MsgPulseResp, env.RequestID, pulse.Clock, pulse)

	case protocol.MsgPeerContextReq:
		var req protocol.PeerContextRequest
		if err := env.DecodePayload(&req); err != nil {
			return invalid(err)
		}
		s.reply(conn, protocol.MsgPeerContextResp, env.RequestID, nil, s.locks.PeerContext(ws, req.FilePath, req.Limit))

	default:
		s.sendError(conn, env.RequestID, "unknown_message", "unsupported message type: "+clip(string(env.Type), 64))
	}
	return true
}

func (s *Server) handleRegister(conn *clientConn, env protocol.Envelope) bool {
	var req protocol.RegisterRequest
	if err := env.DecodePayload(&req); err != nil {
		s.sendError(conn, env.RequestID, "invalid_payload", err.Error())
		return false
	}
	if conn.nodeID != "" {
		s.sendError(conn, env.RequestID, "already_registered", "this connection is already registered")
		return false
	}
	if !conn.authed && !s.checkToken(req.AuthToken) {
		s.sendError(conn, env.RequestID, "unauthorized", "invalid or missing auth token")
		return false
	}
	if req.NodeID == "" {
		req.NodeID = env.NodeID
	}
	if req.WorkspaceID == "" {
		req.WorkspaceID = env.WorkspaceID
	}

	s.mu.Lock()
	h := s.hubs[req.WorkspaceID]
	if h == nil {
		h = &hub{clients: make(map[string]*clientConn)}
		s.hubs[req.WorkspaceID] = h
	}
	h.refs++
	s.mu.Unlock()

	h.mu.Lock()
	defer h.mu.Unlock()
	resp, missed, err := s.locks.RegisterPeer(req, env.Clock)
	if err != nil {
		s.dropHubRef(req.WorkspaceID, h)
		s.sendError(conn, env.RequestID, "register_rejected", err.Error())
		return false
	}
	// A daemon that reconnects before its dead connection timed out replaces it.
	if old := h.clients[req.NodeID]; old != nil {
		old.close(websocket.ClosePolicyViolation, "replaced by a newer connection")
		h.activity.remove(req.NodeID) // it may have stopped sharing meanwhile; else it sends it again
	}
	conn.hub, conn.nodeID, conn.workspaceID, conn.authed = h, req.NodeID, req.WorkspaceID, true
	h.clients[req.NodeID] = conn
	conn.ws.SetReadLimit(maxWSMessageBytes)

	s.reply(conn, protocol.MsgRegisterAck, env.RequestID, resp.Clock, resp)
	seq := req.LastSeq
	for _, p := range missed {
		seq = p.Seq
		s.send(conn, protocol.MsgPatchBroadcast, "", p.OwnerNodeID, p.Clock, p)
	}
	s.reply(conn, protocol.MsgSyncReady, "", nil, protocol.SyncReady{Seq: seq})
	return true
}

func (s *Server) dropHubRef(workspaceID string, h *hub) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if h.refs--; h.refs == 0 {
		delete(s.hubs, workspaceID)
	}
}

func (s *Server) disconnectClient(conn *clientConn, graceful bool) {
	s.mu.Lock()
	delete(s.conns, conn)
	s.mu.Unlock()
	h := conn.hub
	if h == nil {
		return
	}
	defer s.dropHubRef(conn.workspaceID, h)
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.clients[conn.nodeID] != conn {
		return // already replaced; the node is still here
	}
	delete(h.clients, conn.nodeID)
	h.activity.remove(conn.nodeID)
	for _, ev := range s.locks.UnregisterPeer(conn.workspaceID, conn.nodeID, graceful) {
		s.broadcastLocked(h, conn.workspaceID, conn.nodeID, "server", protocol.MsgLockEvent, ev.Lock.Clock, ev)
	}
}

func encode(workspaceID, from string, typ protocol.MessageType, reqID string, clock protocol.VectorClock, payload any) ([]byte, error) {
	env, err := protocol.NewEnvelope(typ, reqID, workspaceID, from, clock, payload)
	if err != nil {
		return nil, err
	}
	return json.Marshal(env)
}

// broadcastLocked queues a message for everyone in the room except one node. It is encoded
// once, whatever the size of the room. The caller holds h.mu.
func (s *Server) broadcastLocked(h *hub, workspaceID, exceptNodeID, from string, typ protocol.MessageType, clock protocol.VectorClock, payload any) {
	if _, onlyMember := h.clients[exceptNodeID]; len(h.clients) == 0 || (onlyMember && len(h.clients) == 1) {
		return
	}
	msg, err := encode(workspaceID, from, typ, "", clock, payload)
	if err != nil {
		s.logger.Printf("[server] encode %s: %v", typ, err)
		return
	}
	for nodeID, c := range h.clients {
		if nodeID != exceptNodeID {
			s.queue(c, msg)
		}
	}
}

func (s *Server) queue(c *clientConn, msg []byte) {
	if c.queue(msg) {
		s.slowDisconnects.Add(1)
		s.logger.Printf("[server] disconnecting slow client %q", c.nodeID)
	}
}

func (s *Server) send(c *clientConn, typ protocol.MessageType, reqID, from string, clock protocol.VectorClock, payload any) {
	msg, err := encode(c.workspaceID, from, typ, reqID, clock, payload)
	if err != nil {
		s.logger.Printf("[server] encode %s: %v", typ, err)
		return
	}
	s.queue(c, msg)
}

func (s *Server) reply(c *clientConn, typ protocol.MessageType, reqID string, clock protocol.VectorClock, payload any) {
	s.send(c, typ, reqID, "server", clock, payload)
}

func (s *Server) sendError(c *clientConn, reqID, code, msg string) {
	s.reply(c, protocol.MsgError, reqID, nil, protocol.ErrorPayload{Code: code, Message: msg})
}
