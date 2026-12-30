package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/ast"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// Config configures the Local Edge Daemon.
type Config struct {
	WorkspaceRoot     string
	WorkspaceID       string
	InviteCode        string // Cryptographic team invite code (derives both opaque room ID and AES-256-GCM key)
	BranchScope       bool   // Scope workspace ID by active git branch to prevent cross-branch sync
	SyncCode          bool   // Opt-in plaintext code sync for private self-hosted servers (default false)
	E2EEKey           string // Optional manual team passphrase for AES-256-GCM E2EE
	DisableE2EE       bool   // If true, disables E2EE live sync (strict metadata-only mode)
	Developer         string
	Agent             string
	ServerURL         string
	AuthToken         string
	SocketPath        string
	HeartbeatInterval time.Duration
	DebounceDuration  time.Duration
	Logger            *log.Logger
}

// Daemon is the Local Edge Daemon that bridges local AI agents (via MCP + IPC),
// the local filesystem (fsnotify + Tree-sitter AST merge + Loop Guard + Shadow Patcher),
// and the Central Coordination Server (WebSocket).
type Daemon struct {
	cfg       Config
	baseWS    string
	nodeID    string
	gitBranch string
	e2eeKey   []byte
	logger    *log.Logger
	startedAt time.Time
	loopGuard *LoopGuard
	shadow    *ShadowPatcher
	ipcServer *IPCServer
	cancelFn  context.CancelFunc

	mu              sync.RWMutex
	clock           protocol.VectorClock
	serverConnected bool
	wsConn          *websocket.Conn
	wsWriteMu       sync.Mutex
	pending         map[string]chan protocol.Envelope
	localLocks      map[string]protocol.SymbolLock
	knownPeers      map[string]protocol.ActiveAgent
	recentPatches   []protocol.PatchRecord

	debounceMu     sync.Mutex
	debounceTimers map[string]*time.Timer
}

// New creates a new Local Edge Daemon.
func New(cfg Config) (*Daemon, error) {
	if cfg.WorkspaceRoot == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		cfg.WorkspaceRoot = wd
	}
	absRoot, err := filepath.Abs(cfg.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	cfg.WorkspaceRoot = absRoot

	gitBranch := protocol.DetectGitBranch(absRoot)
	gitRemote := protocol.GitRemoteOrigin(absRoot)

	baseWS := cfg.WorkspaceID
	var e2eeKey []byte
	if strings.TrimSpace(cfg.InviteCode) != "" {
		roomID, key, err := protocol.DeriveFromInviteCode(cfg.InviteCode)
		if err != nil {
			return nil, fmt.Errorf("invalid invite code: %w", err)
		}
		if baseWS == "" {
			baseWS = roomID
		}
		if !cfg.DisableE2EE {
			e2eeKey = key
		}
	} else {
		if baseWS == "" {
			baseWS = protocol.DeriveWorkspaceID(absRoot)
		}
		if !cfg.DisableE2EE {
			e2eeKey = protocol.DeriveE2EEKey(baseWS, gitRemote, cfg.E2EEKey)
		}
	}
	cfg.WorkspaceID = protocol.ScopedWorkspaceID(baseWS, gitBranch, cfg.BranchScope)

	if cfg.Developer == "" {
		cfg.Developer = os.Getenv("USER")
		if cfg.Developer == "" {
			cfg.Developer = "developer"
		}
	}
	if cfg.Agent == "" {
		cfg.Agent = "local-agent"
	}
	if cfg.SocketPath == "" {
		cfg.SocketPath = DefaultSocketPath(absRoot)
	}
	if cfg.HeartbeatInterval <= 0 {
		cfg.HeartbeatInterval = 15 * time.Second
	}
	if cfg.DebounceDuration <= 0 {
		cfg.DebounceDuration = 150 * time.Millisecond
	}
	logger := cfg.Logger
	if logger == nil {
		logger = log.Default()
	}

	guard := NewLoopGuard(10 * time.Second)
	shadow := NewShadowPatcher(absRoot, guard)

	d := &Daemon{
		cfg:            cfg,
		baseWS:         baseWS,
		nodeID:         generateNodeID(cfg.Developer),
		gitBranch:      gitBranch,
		e2eeKey:        e2eeKey,
		logger:         logger,
		startedAt:      time.Now().UTC(),
		loopGuard:      guard,
		shadow:         shadow,
		clock:          protocol.NewVectorClock(),
		pending:        make(map[string]chan protocol.Envelope),
		localLocks:     make(map[string]protocol.SymbolLock),
		knownPeers:     make(map[string]protocol.ActiveAgent),
		debounceTimers: make(map[string]*time.Timer),
	}
	d.ipcServer = NewIPCServer(cfg.SocketPath, d.handleIPC)
	return d, nil
}

// SocketPath returns the active local IPC endpoint.
func (d *Daemon) SocketPath() string { return d.cfg.SocketPath }

// NodeID returns the daemon's unique node identifier.
func (d *Daemon) NodeID() string { return d.nodeID }

// Run starts the filesystem watcher, branch watcher, WebSocket server connector, and local IPC server.
func (d *Daemon) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.mu.Lock()
	d.cancelFn = cancel
	d.mu.Unlock()

	d.logger.Printf("[daemon] starting node=%s workspace=%s branch=%s root=%s socket=%s",
		d.nodeID, d.cfg.WorkspaceID, d.gitBranch, d.cfg.WorkspaceRoot, d.cfg.SocketPath)

	d.seedSnapshots()

	errCh := make(chan error, 2)

	go func() {
		if err := d.ipcServer.Start(runCtx); err != nil {
			errCh <- fmt.Errorf("ipc server: %w", err)
		}
	}()

	go func() {
		if err := d.runWatcher(runCtx); err != nil {
			errCh <- fmt.Errorf("fs watcher: %w", err)
		}
	}()

	if d.cfg.BranchScope {
		go d.runBranchWatcher(runCtx)
	}

	if d.cfg.ServerURL != "" {
		go d.runServerConnector(runCtx)
	}

	select {
	case <-runCtx.Done():
		d.closeWS()
		return nil
	case err := <-errCh:
		d.closeWS()
		return err
	}
}

func (d *Daemon) runBranchWatcher(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			newBranch := protocol.DetectGitBranch(d.cfg.WorkspaceRoot)
			d.mu.Lock()
			changed := newBranch != d.gitBranch
			if changed {
				oldWS := d.cfg.WorkspaceID
				d.gitBranch = newBranch
				d.cfg.WorkspaceID = protocol.ScopedWorkspaceID(d.baseWS, newBranch, d.cfg.BranchScope)
				d.logger.Printf("[daemon] git branch switched -> %s (workspace %s -> %s), reconnecting...",
					newBranch, oldWS, d.cfg.WorkspaceID)
			}
			d.mu.Unlock()
			if changed {
				// Closing WS triggers runServerConnector to immediately re-register in the new branch room.
				d.closeWS()
			}
		}
	}
}

func (d *Daemon) seedSnapshots() {
	_ = filepath.WalkDir(d.cfg.WorkspaceRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if path != d.cfg.WorkspaceRoot && shouldIgnoreDir(entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if shouldIgnoreFile(entry.Name()) {
			return nil
		}
		info, err := entry.Info()
		if err != nil || info.Size() > 512*1024 {
			return nil
		}
		rel, err := filepath.Rel(d.cfg.WorkspaceRoot, path)
		if err != nil {
			return nil
		}
		if data, err := os.ReadFile(path); err == nil {
			d.shadow.RecordSnapshot(rel, data)
		}
		return nil
	})
}

func (d *Daemon) runWatcher(ctx context.Context) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer watcher.Close()

	_ = filepath.WalkDir(d.cfg.WorkspaceRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			if path != d.cfg.WorkspaceRoot && shouldIgnoreDir(entry.Name()) {
				return filepath.SkipDir
			}
			_ = watcher.Add(path)
		}
		return nil
	})

	for {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-watcher.Events:
			if !ok {
				return nil
			}
			if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
				continue
			}
			if event.Op&(fsnotify.Write|fsnotify.Create) != 0 {
				if info, statErr := os.Stat(event.Name); statErr == nil && info.IsDir() {
					if !shouldIgnoreDir(info.Name()) {
						_ = watcher.Add(event.Name)
					}
					continue
				}
			}
			rel, relErr := filepath.Rel(d.cfg.WorkspaceRoot, event.Name)
			if relErr != nil {
				continue
			}
			norm := protocol.NormalizeFilePath(rel)
			if shouldIgnorePath(norm) {
				continue
			}
			d.scheduleFileChange(norm, event.Name)

		case watchErr, ok := <-watcher.Errors:
			if !ok {
				return nil
			}
			d.logger.Printf("[daemon] watcher error: %v", watchErr)
		}
	}
}

func (d *Daemon) scheduleFileChange(normPath, absPath string) {
	d.debounceMu.Lock()
	defer d.debounceMu.Unlock()
	if t, ok := d.debounceTimers[normPath]; ok {
		t.Stop()
	}
	d.debounceTimers[normPath] = time.AfterFunc(d.cfg.DebounceDuration, func() {
		d.processLocalFileChange(normPath, absPath)
	})
}

func (d *Daemon) processLocalFileChange(normPath, absPath string) {
	newBytes, err := os.ReadFile(absPath)
	if os.IsNotExist(err) {
		d.processLocalFileDelete(normPath)
		return
	}
	if err != nil {
		return
	}
	newHash := HashBytes(newBytes)

	// Loop Guard check: suppress echoes from remote patches or AST merges we just wrote.
	if d.loopGuard.ShouldSuppress(normPath, newHash) {
		d.logger.Printf("[daemon] loop-guard suppressed remote echo: %s", normPath)
		return
	}

	// If this node currently holds an active lock on normPath, defer broadcasting until
	// release_symbol_lock so peers only receive atomic, completed edits and the baseline stays intact.
	if d.ownsLockOnFile(normPath) {
		return
	}

	oldBytes, _ := d.shadow.GetSnapshot(normPath)
	if HashBytes(oldBytes) == newHash {
		return
	}

	// Build AST SymbolPatches so peers editing DIFFERENT symbols in the same file can AST-merge cleanly!
	symPatches, _ := ast.BuildSymbolPatches(normPath, oldBytes, newBytes)

	symbolName := "*"
	if len(symPatches) > 0 {
		names := make([]string, 0, len(symPatches))
		for _, sp := range symPatches {
			names = append(names, sp.SymbolName)
		}
		symbolName = strings.Join(names, ",")
	}

	rawDiff := GenerateUnifiedDiff(normPath, string(oldBytes), string(newBytes))
	var diff string
	var content string
	var outSymPatches []protocol.SymbolPatch
	var encryptedPayload string

	if len(d.e2eeKey) == 32 {
		if enc, encErr := protocol.EncryptPatchBundle(d.e2eeKey, protocol.SecretPatchBundle{
			Content:       string(newBytes),
			UnifiedDiff:   rawDiff,
			SymbolPatches: symPatches,
		}); encErr == nil {
			encryptedPayload = enc
		}
	} else if d.cfg.SyncCode {
		diff = rawDiff
		content = string(newBytes)
		outSymPatches = symPatches
	}
	d.shadow.RecordSnapshot(normPath, newBytes)

	d.mu.Lock()
	d.clock.Tick(d.nodeID)
	clk := d.clock.Clone()
	patch := protocol.PatchRecord{
		WorkspaceID:      d.cfg.WorkspaceID,
		FilePath:         normPath,
		SymbolName:       symbolName,
		OwnerNodeID:      d.nodeID,
		Developer:        d.cfg.Developer,
		Agent:            d.cfg.Agent,
		Summary:          fmt.Sprintf("local edit on %s::%s", normPath, symbolName),
		UnifiedDiff:      diff,
		Content:          content,
		ContentHash:      newHash,
		SymbolPatches:    outSymPatches,
		EncryptedPayload: encryptedPayload,
		Timestamp:        time.Now().UTC(),
		Clock:            clk,
	}
	d.appendPatchLocked(patch)
	d.mu.Unlock()

	if d.isServerConnected() {
		env, err := protocol.NewEnvelope(protocol.MsgPatchBroadcast, "", d.cfg.WorkspaceID, d.nodeID, clk, patch)
		if err == nil {
			_ = d.sendWS(env)
		}
	}
}

func (d *Daemon) processLocalFileDelete(normPath string) {
	if d.loopGuard.ShouldSuppress(normPath, "DELETED") {
		return
	}
	if _, existed := d.shadow.GetSnapshot(normPath); !existed {
		return
	}
	var encryptedPayload string
	deletedFlag := false
	if len(d.e2eeKey) == 32 {
		if enc, err := protocol.EncryptPatchBundle(d.e2eeKey, protocol.SecretPatchBundle{Deleted: true}); err == nil {
			encryptedPayload = enc
		}
	} else if d.cfg.SyncCode {
		deletedFlag = true
	}

	d.mu.Lock()
	d.clock.Tick(d.nodeID)
	clk := d.clock.Clone()
	patch := protocol.PatchRecord{
		WorkspaceID:      d.cfg.WorkspaceID,
		FilePath:         normPath,
		SymbolName:       "*",
		OwnerNodeID:      d.nodeID,
		Developer:        d.cfg.Developer,
		Agent:            d.cfg.Agent,
		Summary:          fmt.Sprintf("deleted %s", normPath),
		EncryptedPayload: encryptedPayload,
		Deleted:          deletedFlag,
		Timestamp:        time.Now().UTC(),
		Clock:            clk,
	}
	d.appendPatchLocked(patch)
	d.mu.Unlock()

	if d.isServerConnected() {
		env, err := protocol.NewEnvelope(protocol.MsgPatchBroadcast, "", d.cfg.WorkspaceID, d.nodeID, clk, patch)
		if err == nil {
			_ = d.sendWS(env)
		}
	}
}

func (d *Daemon) runServerConnector(ctx context.Context) {
	backoff := 500 * time.Millisecond
	for {
		if ctx.Err() != nil {
			return
		}
		err := d.connectAndServeWS(ctx)
		if ctx.Err() != nil {
			return
		}
		d.logger.Printf("[daemon] server connection lost (%v), reconnecting in %s", err, backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff < 5*time.Second {
			backoff *= 2
		}
	}
}

func (d *Daemon) connectAndServeWS(ctx context.Context) error {
	headers := http.Header{}
	if d.cfg.AuthToken != "" {
		headers.Set("Authorization", "Bearer "+d.cfg.AuthToken)
	}
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, d.cfg.ServerURL, headers)
	if err != nil {
		return err
	}

	d.mu.Lock()
	d.wsConn = conn
	d.serverConnected = true
	d.clock.Tick(d.nodeID)
	clk := d.clock.Clone()
	d.mu.Unlock()

	defer func() {
		d.mu.Lock()
		d.serverConnected = false
		if d.wsConn == conn {
			d.wsConn = nil
		}
		for reqID, ch := range d.pending {
			close(ch)
			delete(d.pending, reqID)
		}
		d.mu.Unlock()
		_ = conn.Close()
	}()

	host, _ := os.Hostname()
	regEnv, err := protocol.NewEnvelope(protocol.MsgRegister, newReqID(), d.cfg.WorkspaceID, d.nodeID, clk, protocol.RegisterRequest{
		NodeID:      d.nodeID,
		WorkspaceID: d.cfg.WorkspaceID,
		GitBranch:   d.gitBranch,
		Developer:   d.cfg.Developer,
		Agent:       d.cfg.Agent,
		Hostname:    host,
		AuthToken:   d.cfg.AuthToken,
	})
	if err != nil {
		return err
	}
	if err := d.sendWS(regEnv); err != nil {
		return err
	}

	hbCtx, hbCancel := context.WithCancel(ctx)
	defer hbCancel()
	go func() {
		ticker := time.NewTicker(d.cfg.HeartbeatInterval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case <-ticker.C:
				d.mu.RLock()
				c := d.clock.Clone()
				d.mu.RUnlock()
				hb, err := protocol.NewEnvelope(protocol.MsgHeartbeat, "", d.cfg.WorkspaceID, d.nodeID, c, protocol.HeartbeatPayload{
					NodeID:      d.nodeID,
					WorkspaceID: d.cfg.WorkspaceID,
				})
				if err == nil {
					_ = d.sendWS(hb)
				}
			}
		}
	}()

	for {
		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			return err
		}
		d.handleServerEnvelope(env)
	}
}

func (d *Daemon) handleServerEnvelope(env protocol.Envelope) {
	d.mu.Lock()
	d.clock.Merge(env.Clock)
	if env.RequestID != "" {
		if ch, ok := d.pending[env.RequestID]; ok {
			delete(d.pending, env.RequestID)
			d.mu.Unlock()
			ch <- env
			return
		}
	}
	d.mu.Unlock()

	switch env.Type {
	case protocol.MsgRegisterAck:
		var resp protocol.RegisterResponse
		if err := env.DecodePayload(&resp); err == nil {
			d.mu.Lock()
			d.localLocks = make(map[string]protocol.SymbolLock)
			for _, l := range resp.ActiveLocks {
				d.localLocks[l.Key] = l
			}
			d.knownPeers = make(map[string]protocol.ActiveAgent)
			for _, p := range resp.ActivePeers {
				d.knownPeers[p.NodeID] = p
			}
			d.mu.Unlock()
			d.logger.Printf("[daemon] connected to central server (%s)", resp.Message)
		}

	case protocol.MsgLockEvent:
		var ev protocol.LockEvent
		if err := env.DecodePayload(&ev); err == nil {
			d.mu.Lock()
			if ev.Action == "acquired" {
				d.localLocks[ev.Lock.Key] = ev.Lock
			} else {
				delete(d.localLocks, ev.Lock.Key)
			}
			d.mu.Unlock()
		}

	case protocol.MsgPatchBroadcast:
		var patch protocol.PatchRecord
		if err := env.DecodePayload(&patch); err == nil {
			if patch.OwnerNodeID == d.nodeID {
				return
			}
			// Decrypt AES-256-GCM payload locally if present.
			if patch.EncryptedPayload != "" && len(d.e2eeKey) == 32 {
				bundle, decErr := protocol.DecryptPatchBundle(d.e2eeKey, patch.EncryptedPayload)
				if decErr != nil {
					d.logger.Printf("[daemon] failed decrypting E2EE patch %s: %v", patch.FilePath, decErr)
					return
				}
				patch.Content = bundle.Content
				patch.UnifiedDiff = bundle.UnifiedDiff
				patch.SymbolPatches = bundle.SymbolPatches
				patch.Deleted = bundle.Deleted
				patch.EncryptedPayload = ""
			}
			d.mu.Lock()
			d.appendPatchLocked(patch)
			d.mu.Unlock()

			applied, astMerged, conflict, err := d.shadow.ApplyRemotePatch(patch)
			if err != nil {
				d.logger.Printf("[daemon] failed applying remote patch %s: %v", patch.FilePath, err)
			} else if conflict != nil {
				d.logger.Printf("[daemon] SHADOW CONFLICT on %s from %s (%s) -> %s",
					conflict.FilePath, conflict.RemoteDeveloper, conflict.RemoteAgent, conflict.ShadowPath)
			} else if astMerged {
				d.logger.Printf("[daemon] AST-MERGED remote symbol patch %s::%s from %s (%s) without touching local edits",
					patch.FilePath, patch.SymbolName, patch.Developer, patch.Agent)
			} else if applied {
				d.logger.Printf("[daemon] applied remote patch %s::%s from %s (%s)",
					patch.FilePath, patch.SymbolName, patch.Developer, patch.Agent)
			}
		}

	case protocol.MsgError:
		var ep protocol.ErrorPayload
		if err := env.DecodePayload(&ep); err == nil {
			d.logger.Printf("[daemon] server error [%s]: %s", ep.Code, ep.Message)
		}
	}
}

func (d *Daemon) callServer(ctx context.Context, msgType protocol.MessageType, payload any) (protocol.Envelope, error) {
	reqID := newReqID()
	ch := make(chan protocol.Envelope, 1)

	d.mu.Lock()
	if !d.serverConnected || d.wsConn == nil {
		d.mu.Unlock()
		return protocol.Envelope{}, fmt.Errorf("central server not connected")
	}
	d.clock.Tick(d.nodeID)
	clk := d.clock.Clone()
	d.pending[reqID] = ch
	d.mu.Unlock()

	env, err := protocol.NewEnvelope(msgType, reqID, d.cfg.WorkspaceID, d.nodeID, clk, payload)
	if err != nil {
		d.mu.Lock()
		delete(d.pending, reqID)
		d.mu.Unlock()
		return protocol.Envelope{}, err
	}
	if err := d.sendWS(env); err != nil {
		d.mu.Lock()
		delete(d.pending, reqID)
		d.mu.Unlock()
		return protocol.Envelope{}, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return protocol.Envelope{}, fmt.Errorf("server connection closed during request")
		}
		return resp, nil
	case <-ctx.Done():
		d.mu.Lock()
		delete(d.pending, reqID)
		d.mu.Unlock()
		return protocol.Envelope{}, ctx.Err()
	case <-time.After(8 * time.Second):
		d.mu.Lock()
		delete(d.pending, reqID)
		d.mu.Unlock()
		return protocol.Envelope{}, fmt.Errorf("server request timed out")
	}
}

func (d *Daemon) handleIPC(ctx context.Context, req protocol.Envelope) protocol.Envelope {
	switch req.Type {
	case protocol.MsgAcquireLock:
		var body protocol.AcquireLockRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		safePath, err := protocol.SafeRelativePath(body.FilePath)
		if err != nil {
			return d.ipcError(req.RequestID, "invalid_path", err.Error())
		}
		body.FilePath = safePath
		if body.Developer == "" {
			body.Developer = d.cfg.Developer
		}
		if body.Agent == "" {
			body.Agent = d.cfg.Agent
		}
		if d.isServerConnected() {
			respEnv, err := d.callServer(ctx, protocol.MsgAcquireLock, body)
			if err == nil {
				var lockResp protocol.AcquireLockResponse
				if decErr := respEnv.DecodePayload(&lockResp); decErr == nil {
					if lockResp.Granted && lockResp.Lock != nil {
						d.mu.Lock()
						d.localLocks[lockResp.Lock.Key] = *lockResp.Lock
						d.mu.Unlock()
					} else if !lockResp.Granted {
						// Suggest free AST symbols in the same file so the agent can stay productive!
						lockResp.FreeSymbols = d.freeSymbolsForFile(safePath)
						enriched, _ := protocol.NewEnvelope(protocol.MsgAcquireLockResp, req.RequestID, d.cfg.WorkspaceID, d.nodeID, respEnv.Clock, lockResp)
						return enriched
					}
				}
				return respEnv
			}
		}
		return d.acquireLocalFallback(req.RequestID, body)

	case protocol.MsgReleaseLock:
		var body protocol.ReleaseLockRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		safePath, err := protocol.SafeRelativePath(body.FilePath)
		if err != nil {
			return d.ipcError(req.RequestID, "invalid_path", err.Error())
		}
		body.FilePath = safePath

		absPath := filepath.Join(d.cfg.WorkspaceRoot, filepath.FromSlash(safePath))
		if data, err := os.ReadFile(absPath); err == nil {
			if body.ContentHash == "" {
				body.ContentHash = HashBytes(data)
			}
			rawDiff := body.UnifiedDiff
			rawSyms := body.SymbolPatches
			if oldData, ok := d.shadow.GetSnapshot(safePath); ok {
				if rawDiff == "" {
					rawDiff = GenerateUnifiedDiff(safePath, string(oldData), string(data))
				}
				if len(rawSyms) == 0 {
					if sp, err := ast.BuildSymbolPatches(safePath, oldData, data); err == nil {
						rawSyms = sp
					}
				}
			}

			if len(d.e2eeKey) == 32 {
				if enc, encErr := protocol.EncryptPatchBundle(d.e2eeKey, protocol.SecretPatchBundle{
					Content:       string(data),
					UnifiedDiff:   rawDiff,
					SymbolPatches: rawSyms,
				}); encErr == nil {
					body.EncryptedPayload = enc
				}
				// Zero-knowledge on wire: strip all plaintext code before sending to server.
				body.Content = ""
				body.UnifiedDiff = ""
				body.SymbolPatches = nil
			} else if d.cfg.SyncCode {
				if body.Content == "" {
					body.Content = string(data)
				}
				body.UnifiedDiff = rawDiff
				body.SymbolPatches = rawSyms
			} else {
				// Metadata-only fallback when E2EE is disabled and SyncCode is false.
				body.Content = ""
				body.UnifiedDiff = ""
				body.SymbolPatches = nil
			}
			d.shadow.RecordSnapshot(safePath, data)
		}

		if d.isServerConnected() {
			respEnv, err := d.callServer(ctx, protocol.MsgReleaseLock, body)
			if err == nil {
				d.mu.Lock()
				delete(d.localLocks, protocol.LockKey(safePath, body.SymbolName))
				d.mu.Unlock()
				return respEnv
			}
		}
		return d.releaseLocalFallback(req.RequestID, body)

	case protocol.MsgForceUnlock:
		var body protocol.ForceUnlockRequest
		_ = req.DecodePayload(&body)
		if d.isServerConnected() {
			if respEnv, err := d.callServer(ctx, protocol.MsgForceUnlock, body); err == nil {
				d.mu.Lock()
				for k, l := range d.localLocks {
					if l.OwnerNodeID == d.nodeID {
						delete(d.localLocks, k)
					}
				}
				d.mu.Unlock()
				return respEnv
			}
		}
		d.mu.Lock()
		count := 0
		for k, l := range d.localLocks {
			if l.OwnerNodeID == d.nodeID {
				delete(d.localLocks, k)
				count++
			}
		}
		d.mu.Unlock()
		out, _ := protocol.NewEnvelope(protocol.MsgForceUnlockResp, req.RequestID, d.cfg.WorkspaceID, d.nodeID, nil, protocol.ForceUnlockResponse{
			ReleasedCount: count,
			Message:       fmt.Sprintf("force-unlocked %d local lock(s)", count),
		})
		return out

	case protocol.MsgResolveConflict:
		var body protocol.ResolveConflictRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		res, err := d.shadow.ResolveConflict(body.FilePath, body.Strategy)
		if err != nil {
			return d.ipcError(req.RequestID, "resolve_failed", err.Error())
		}
		out, _ := protocol.NewEnvelope(protocol.MsgResolveConflictResp, req.RequestID, d.cfg.WorkspaceID, d.nodeID, nil, res)
		return out

	case protocol.MsgPulseReq:
		var pulse protocol.PulseResponse
		if d.isServerConnected() {
			if respEnv, err := d.callServer(ctx, protocol.MsgPulseReq, nil); err == nil {
				_ = respEnv.DecodePayload(&pulse)
			}
		} else {
			pulse = d.localPulse()
		}
		pulse.GitBranch = d.gitBranch
		pulse.ShadowConflicts = d.shadow.Conflicts()
		out, _ := protocol.NewEnvelope(protocol.MsgPulseResp, req.RequestID, d.cfg.WorkspaceID, d.nodeID, pulse.Clock, pulse)
		return out

	case protocol.MsgPeerContextReq:
		var body protocol.PeerContextRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		safePath, err := protocol.SafeRelativePath(body.FilePath)
		if err != nil {
			return d.ipcError(req.RequestID, "invalid_path", err.Error())
		}
		body.FilePath = safePath

		var ctxResp protocol.PeerContextResponse
		if d.isServerConnected() {
			if respEnv, err := d.callServer(ctx, protocol.MsgPeerContextReq, body); err == nil {
				_ = respEnv.DecodePayload(&ctxResp)
			}
		} else {
			ctxResp = d.localPeerContext(safePath, body.Limit)
		}
		// Decrypt E2EE diffs locally so the AI agent receives rich peer diff context without exposing plaintext to the server.
		if len(d.e2eeKey) == 32 {
			for i := range ctxResp.RecentPatches {
				if ctxResp.RecentPatches[i].EncryptedPayload != "" {
					if bundle, err := protocol.DecryptPatchBundle(d.e2eeKey, ctxResp.RecentPatches[i].EncryptedPayload); err == nil {
						ctxResp.RecentPatches[i].UnifiedDiff = bundle.UnifiedDiff
						ctxResp.RecentPatches[i].EncryptedPayload = ""
					}
				}
			}
		}
		ctxResp.ShadowConflicts = d.shadow.ConflictsForFile(safePath)

		absPath := filepath.Join(d.cfg.WorkspaceRoot, filepath.FromSlash(safePath))
		if data, err := os.ReadFile(absPath); err == nil {
			if syms, err := ast.ExtractSymbols(safePath, data); err == nil {
				for _, s := range syms {
					ctxResp.Symbols = append(ctxResp.Symbols, fmt.Sprintf("%s (%s:%d-%d)", s.Name, s.Kind, s.StartLine, s.EndLine))
				}
			}
		}
		ctxResp.FreeSymbols = d.freeSymbolsForFile(safePath)

		out, _ := protocol.NewEnvelope(protocol.MsgPeerContextResp, req.RequestID, d.cfg.WorkspaceID, d.nodeID, nil, ctxResp)
		return out

	case protocol.MsgStatusReq:
		status := d.buildStatus(ctx)
		out, _ := protocol.NewEnvelope(protocol.MsgStatusResp, req.RequestID, d.cfg.WorkspaceID, d.nodeID, nil, status)
		return out

	case protocol.MsgShutdown:
		out, _ := protocol.NewEnvelope(protocol.MsgShutdownResp, req.RequestID, d.cfg.WorkspaceID, d.nodeID, nil, map[string]any{
			"stopped": true,
			"message": "daemon shutting down cleanly",
		})
		d.mu.RLock()
		cancelFn := d.cancelFn
		d.mu.RUnlock()
		if cancelFn != nil {
			go func() {
				time.Sleep(50 * time.Millisecond)
				cancelFn()
			}()
		}
		return out

	default:
		return d.ipcError(req.RequestID, "unknown_message", "unsupported IPC message: "+string(req.Type))
	}
}

func (d *Daemon) freeSymbolsForFile(safePath string) []string {
	absPath := filepath.Join(d.cfg.WorkspaceRoot, filepath.FromSlash(safePath))
	data, err := os.ReadFile(absPath)
	if err != nil {
		return nil
	}
	syms, err := ast.ExtractSymbols(safePath, data)
	if err != nil || len(syms) == 0 {
		return nil
	}

	d.mu.RLock()
	locked := make([]protocol.SymbolLock, 0)
	for _, l := range d.localLocks {
		if l.FilePath == safePath && l.OwnerNodeID != d.nodeID {
			locked = append(locked, l)
		}
	}
	d.mu.RUnlock()

	var free []string
	for _, s := range syms {
		conflict := false
		for _, l := range locked {
			if protocol.LocksConflict(l.FilePath, l.SymbolName, safePath, s.Name) {
				conflict = true
				break
			}
		}
		if !conflict {
			free = append(free, s.Name)
		}
	}
	return free
}

func (d *Daemon) buildStatus(ctx context.Context) protocol.StatusResponse {
	pulse := d.localPulse()
	if d.isServerConnected() {
		if respEnv, err := d.callServer(ctx, protocol.MsgPulseReq, nil); err == nil {
			_ = respEnv.DecodePayload(&pulse)
		}
	}
	return protocol.StatusResponse{
		Running:         true,
		NodeID:          d.nodeID,
		WorkspaceID:     d.cfg.WorkspaceID,
		WorkspaceRoot:   d.cfg.WorkspaceRoot,
		GitBranch:       d.gitBranch,
		Developer:       d.cfg.Developer,
		Agent:           d.cfg.Agent,
		ServerURL:       d.cfg.ServerURL,
		ServerConnected: d.isServerConnected(),
		SocketPath:      d.cfg.SocketPath,
		ActiveLocks:     pulse.ActiveLocks,
		ActivePeers:     pulse.ActiveAgents,
		ShadowConflicts: d.shadow.Conflicts(),
		ASTMergeCount:   d.shadow.ASTMergeCount(),
		UptimeSeconds:   int64(time.Since(d.startedAt).Seconds()),
	}
}

func (d *Daemon) acquireLocalFallback(reqID string, req protocol.AcquireLockRequest) protocol.Envelope {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now().UTC()
	norm := protocol.NormalizeFilePath(req.FilePath)
	sym := req.SymbolName
	if sym == "" {
		sym = "*"
	}
	key := protocol.LockKey(norm, sym)
	d.clock.Tick(d.nodeID)
	lock := protocol.SymbolLock{
		ID:               "local-" + newReqID(),
		Key:              key,
		WorkspaceID:      d.cfg.WorkspaceID,
		FilePath:         norm,
		SymbolName:       sym,
		OwnerNodeID:      d.nodeID,
		Developer:        d.cfg.Developer,
		Agent:            d.cfg.Agent,
		Intent:           req.Intent,
		AcquiredAt:       now,
		ExpiresAt:        now.Add(120 * time.Second),
		EstimatedSeconds: 120,
		Clock:            d.clock.Clone(),
	}
	d.localLocks[key] = lock
	out, _ := protocol.NewEnvelope(protocol.MsgAcquireLockResp, reqID, d.cfg.WorkspaceID, d.nodeID, lock.Clock, protocol.AcquireLockResponse{
		Granted:          true,
		Lock:             &lock,
		RemainingSeconds: 120,
		Message:          fmt.Sprintf("acquired local lock on %s::%s (offline mode)", norm, sym),
	})
	return out
}

func (d *Daemon) releaseLocalFallback(reqID string, req protocol.ReleaseLockRequest) protocol.Envelope {
	d.mu.Lock()
	defer d.mu.Unlock()
	norm := protocol.NormalizeFilePath(req.FilePath)
	sym := req.SymbolName
	if sym == "" {
		sym = "*"
	}
	delete(d.localLocks, protocol.LockKey(norm, sym))
	d.clock.Tick(d.nodeID)
	patch := protocol.PatchRecord{
		ID:            "local-patch-" + newReqID(),
		WorkspaceID:   d.cfg.WorkspaceID,
		FilePath:      norm,
		SymbolName:    sym,
		OwnerNodeID:   d.nodeID,
		Developer:     d.cfg.Developer,
		Agent:         d.cfg.Agent,
		Summary:       req.Summary,
		UnifiedDiff:   req.UnifiedDiff,
		ContentHash:   req.ContentHash,
		SymbolPatches: req.SymbolPatches,
		Timestamp:     time.Now().UTC(),
		Clock:         d.clock.Clone(),
	}
	d.appendPatchLocked(patch)
	out, _ := protocol.NewEnvelope(protocol.MsgReleaseLockResp, reqID, d.cfg.WorkspaceID, d.nodeID, patch.Clock, protocol.ReleaseLockResponse{
		Released: true,
		Patch:    &patch,
		Message:  fmt.Sprintf("released local lock on %s::%s (offline mode)", norm, sym),
	})
	return out
}

func (d *Daemon) localPulse() protocol.PulseResponse {
	d.mu.RLock()
	defer d.mu.RUnlock()
	locks := make([]protocol.SymbolLock, 0, len(d.localLocks))
	for _, l := range d.localLocks {
		locks = append(locks, l)
	}
	peers := make([]protocol.ActiveAgent, 0, len(d.knownPeers)+1)
	if len(d.knownPeers) == 0 {
		peers = append(peers, protocol.ActiveAgent{
			NodeID:      d.nodeID,
			Developer:   d.cfg.Developer,
			Agent:       d.cfg.Agent,
			WorkspaceID: d.cfg.WorkspaceID,
			GitBranch:   d.gitBranch,
			ConnectedAt: d.startedAt,
			LastSeen:    time.Now().UTC(),
			ActiveLocks: locks,
		})
	} else {
		for _, p := range d.knownPeers {
			peers = append(peers, p)
		}
	}
	recent := make([]protocol.PatchRecord, len(d.recentPatches))
	copy(recent, d.recentPatches)
	return protocol.PulseResponse{
		WorkspaceID:     d.cfg.WorkspaceID,
		GitBranch:       d.gitBranch,
		ServerConnected: d.serverConnected,
		ActiveAgents:    peers,
		ActiveLocks:     locks,
		RecentChanges:   recent,
		Clock:           d.clock.Clone(),
	}
}

func (d *Daemon) localPeerContext(filePath string, limit int) protocol.PeerContextResponse {
	if limit <= 0 {
		limit = 10
	}
	norm := protocol.NormalizeFilePath(filePath)
	d.mu.RLock()
	defer d.mu.RUnlock()

	var locks []protocol.SymbolLock
	for _, l := range d.localLocks {
		if l.FilePath == norm {
			locks = append(locks, l)
		}
	}
	var patches []protocol.PatchRecord
	for i := len(d.recentPatches) - 1; i >= 0 && len(patches) < limit; i-- {
		if d.recentPatches[i].FilePath == norm {
			patches = append(patches, d.recentPatches[i])
		}
	}
	return protocol.PeerContextResponse{
		FilePath:      norm,
		ActiveLocks:   locks,
		RecentPatches: patches,
	}
}

func (d *Daemon) appendPatchLocked(p protocol.PatchRecord) {
	d.recentPatches = append(d.recentPatches, p)
	if len(d.recentPatches) > 100 {
		d.recentPatches = d.recentPatches[len(d.recentPatches)-100:]
	}
}

func (d *Daemon) isServerConnected() bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.serverConnected && d.wsConn != nil
}

func (d *Daemon) ownsLockOnFile(normPath string) bool {
	d.mu.RLock()
	defer d.mu.RUnlock()
	for _, l := range d.localLocks {
		if l.OwnerNodeID == d.nodeID && l.FilePath == normPath {
			return true
		}
	}
	return false
}

func (d *Daemon) sendWS(env protocol.Envelope) error {
	d.mu.RLock()
	conn := d.wsConn
	d.mu.RUnlock()
	if conn == nil {
		return fmt.Errorf("not connected")
	}
	d.wsWriteMu.Lock()
	defer d.wsWriteMu.Unlock()
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return conn.WriteJSON(env)
}

func (d *Daemon) closeWS() {
	d.mu.Lock()
	conn := d.wsConn
	d.wsConn = nil
	d.serverConnected = false
	d.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (d *Daemon) ipcError(reqID, code, msg string) protocol.Envelope {
	env, _ := protocol.NewEnvelope(protocol.MsgError, reqID, d.cfg.WorkspaceID, d.nodeID, nil, protocol.ErrorPayload{
		Code:    code,
		Message: msg,
	})
	return env
}

func generateNodeID(dev string) string {
	var b [4]byte
	_, _ = rand.Read(b[:])
	clean := strings.ToLower(strings.ReplaceAll(dev, " ", "-"))
	return fmt.Sprintf("%s-%s", clean, hex.EncodeToString(b[:]))
}

func newReqID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func shouldIgnoreDir(name string) bool {
	switch name {
	case ".git", ".agentsync", "node_modules", "vendor", "dist", "build", ".next", "__pycache__", ".venv", "target":
		return true
	}
	return false
}

func shouldIgnoreFile(name string) bool {
	return strings.HasSuffix(name, ".swp") ||
		strings.HasSuffix(name, ".tmp") ||
		strings.HasSuffix(name, "~") ||
		strings.HasPrefix(name, ".#") ||
		strings.HasPrefix(name, ".agentsync-tmp-") ||
		name == ".DS_Store"
}

func shouldIgnorePath(norm string) bool {
	parts := strings.Split(norm, "/")
	for i, part := range parts {
		if i < len(parts)-1 && shouldIgnoreDir(part) {
			return true
		}
	}
	if len(parts) > 0 && shouldIgnoreFile(parts[len(parts)-1]) {
		return true
	}
	return false
}
