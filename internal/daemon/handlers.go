package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/ast"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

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
		if !d.isServerConnected() {
			return d.acquireOffline(req.RequestID, body)
		}
		var lockResp protocol.AcquireLockResponse
		if err := d.callServer(ctx, protocol.MsgAcquireLock, body, &lockResp); err != nil {
			// Never pretend to hold a lock the server may have given to somebody else.
			return d.ipcError(req.RequestID, "server_error", "could not acquire the lock, please retry: "+err.Error())
		}
		if lockResp.Granted && lockResp.Lock != nil {
			d.mu.Lock()
			d.localLocks[lockResp.Lock.Key] = *lockResp.Lock
			d.mu.Unlock()
		} else {
			// Suggest free AST symbols in the same file so the agent can stay productive!
			lockResp.FreeSymbols = d.freeSymbolsForFile(safePath)
		}
		return d.respond(protocol.MsgAcquireLockResp, req.RequestID, lockResp)

	case protocol.MsgReleaseLock:
		var body protocol.ReleaseLockRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		safePath, err := protocol.SafeRelativePath(body.FilePath)
		if err != nil {
			return d.ipcError(req.RequestID, "invalid_path", err.Error())
		}
		return d.respond(protocol.MsgReleaseLockResp, req.RequestID, d.releaseLock(ctx, safePath, body.SymbolName, body.Summary))

	case protocol.MsgForceUnlock:
		var body protocol.ForceUnlockRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		var resp protocol.ForceUnlockResponse
		if d.isServerConnected() {
			if err := d.callServer(ctx, protocol.MsgForceUnlock, body, &resp); err != nil {
				return d.ipcError(req.RequestID, "server_error", err.Error())
			}
		}
		count := d.dropOwnLocks(func(l protocol.SymbolLock) bool {
			return body.FilePath == "" || l.Key == protocol.LockKey(body.FilePath, body.SymbolName)
		})
		if resp.Message == "" {
			resp = protocol.ForceUnlockResponse{ReleasedCount: count, Message: fmt.Sprintf("force-unlocked %d local lock(s)", count)}
		}
		return d.respond(protocol.MsgForceUnlockResp, req.RequestID, resp)

	case protocol.MsgResolveConflict:
		var body protocol.ResolveConflictRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		d.syncMu.Lock()
		res, err := d.shadow.ResolveConflict(body.FilePath, body.Strategy)
		d.syncMu.Unlock()
		if err != nil {
			return d.ipcError(req.RequestID, "resolve_failed", err.Error())
		}
		d.markDirty(res.FilePath)
		out, _ := protocol.NewEnvelope(protocol.MsgResolveConflictResp, req.RequestID, d.workspaceID(), d.nodeID, nil, res)
		return out

	case protocol.MsgPulseReq:
		return d.respond(protocol.MsgPulseResp, req.RequestID, d.pulse(ctx))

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
		if !d.isServerConnected() || d.callServer(ctx, protocol.MsgPeerContextReq, body, &ctxResp) != nil {
			ctxResp = d.localPeerContext(safePath, body.Limit)
		}
		// Decrypt locally so the agent sees the diffs without the server ever seeing them, and
		// keep only the diff: whole file versions would flood the agent's context.
		for i, p := range ctxResp.RecentPatches {
			diff := p.UnifiedDiff
			if bundle, err := d.openBundle(p); err == nil && bundle != nil {
				diff = bundle.UnifiedDiff
			}
			ctxResp.RecentPatches[i] = p.WithoutCode()
			ctxResp.RecentPatches[i].UnifiedDiff = diff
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

		out, _ := protocol.NewEnvelope(protocol.MsgPeerContextResp, req.RequestID, d.workspaceID(), d.nodeID, nil, ctxResp)
		return out

	case protocol.MsgStatusReq:
		status := d.buildStatus(ctx)
		out, _ := protocol.NewEnvelope(protocol.MsgStatusResp, req.RequestID, d.workspaceID(), d.nodeID, nil, status)
		return out

	case protocol.MsgActivityReport:
		var body protocol.ActivityReport
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		d.recordActivity(body)
		return d.respond(protocol.MsgActivityReport, req.RequestID, nil)

	case protocol.MsgActivityShare:
		var body protocol.ActivityShareRequest
		if err := req.DecodePayload(&body); err != nil {
			return d.ipcError(req.RequestID, "invalid_payload", err.Error())
		}
		reason := d.setActivitySharing(body.On)
		return d.respond(protocol.MsgActivityShareResp, req.RequestID, protocol.ActivityShareResponse{On: body.On && reason == "", Reason: reason})

	case protocol.MsgTeamReq:
		return d.respond(protocol.MsgTeamResp, req.RequestID, d.teamView(ctx))

	case protocol.MsgShutdown:
		out, _ := protocol.NewEnvelope(protocol.MsgShutdownResp, req.RequestID, d.workspaceID(), d.nodeID, nil, map[string]any{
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

// pulse returns the server's view of the room, or the local one while offline.
func (d *Daemon) pulse(ctx context.Context) protocol.PulseResponse {
	var pulse protocol.PulseResponse
	if !d.isServerConnected() || d.callServer(ctx, protocol.MsgPulseReq, nil, &pulse) != nil {
		pulse = d.localPulse()
	}
	pulse.GitBranch = d.branch()
	pulse.ShadowConflicts = d.shadow.Conflicts()
	d.mu.RLock()
	pulse.Warning = d.warning
	d.mu.RUnlock()
	if len(pulse.OutdatedPeers) > 0 {
		pulse.Warning = strings.TrimSpace(fmt.Sprintf("Code is NOT exchanged with %s: their AgentSync is older than 1.5. Ask them to run the install command again. %s",
			strings.Join(pulse.OutdatedPeers, ", "), pulse.Warning))
	}
	return pulse
}

func (d *Daemon) buildStatus(ctx context.Context) protocol.StatusResponse {
	pulse := d.pulse(ctx)
	pending := d.pendingChanges()
	d.mu.RLock()
	defer d.mu.RUnlock()
	return protocol.StatusResponse{
		Running:         true,
		NodeID:          d.nodeID,
		WorkspaceID:     d.cfg.WorkspaceID,
		WorkspaceRoot:   d.cfg.WorkspaceRoot,
		GitBranch:       pulse.GitBranch,
		Developer:       d.cfg.Developer,
		Agent:           d.cfg.Agent,
		ServerURL:       d.cfg.ServerURL,
		ServerConnected: d.ready,
		SocketPath:      d.cfg.SocketPath,
		ActiveLocks:     pulse.ActiveLocks,
		ActivePeers:     pulse.ActiveAgents,
		TotalPeers:      max(pulse.TotalAgents, len(pulse.ActiveAgents)),
		ShadowConflicts: pulse.ShadowConflicts,
		ASTMergeCount:   d.shadow.ASTMergeCount(),
		PendingChanges:  pending,
		LastError:       d.lastErr,
		Warning:         pulse.Warning,
		Version:         d.cfg.Version,
		UptimeSeconds:   int64(time.Since(d.startedAt).Seconds()),
	}
}

// acquireOffline grants a provisional lock while the server is unreachable, unless a teammate
// was known to hold a conflicting one. It is confirmed with the server on reconnect.
func (d *Daemon) acquireOffline(reqID string, req protocol.AcquireLockRequest) protocol.Envelope {
	now := time.Now().UTC()
	sym := strings.TrimSpace(req.SymbolName)
	if sym == "" {
		sym = "*"
	}
	ttl := 120 * time.Second
	if req.TTLSeconds > 0 {
		ttl = min(time.Duration(req.TTLSeconds)*time.Second, maxLockAge)
	}
	d.mu.Lock()
	for _, l := range d.localLocks {
		if l.OwnerNodeID != d.nodeID && l.ExpiresAt.After(now) && protocol.LocksConflict(l.FilePath, l.SymbolName, req.FilePath, sym) {
			blocking := l
			d.mu.Unlock()
			return d.respond(protocol.MsgAcquireLockResp, reqID, protocol.AcquireLockResponse{
				BlockingLock:     &blocking,
				RemainingSeconds: blocking.RemainingSeconds(now),
				Message:          fmt.Sprintf("LOCKED by %s (%s) when the server was last reachable — intent: %q", l.Developer, l.Agent, l.Intent),
			})
		}
	}
	lock := protocol.SymbolLock{
		ID:               "local-" + newReqID(),
		Key:              protocol.LockKey(req.FilePath, sym),
		WorkspaceID:      d.cfg.WorkspaceID,
		FilePath:         req.FilePath,
		SymbolName:       sym,
		OwnerNodeID:      d.nodeID,
		Developer:        req.Developer,
		Agent:            req.Agent,
		Intent:           req.Intent,
		AcquiredAt:       now,
		ExpiresAt:        now.Add(ttl),
		EstimatedSeconds: int(ttl.Seconds()),
	}
	d.localLocks[lock.Key] = lock
	d.mu.Unlock()
	return d.respond(protocol.MsgAcquireLockResp, reqID, protocol.AcquireLockResponse{
		Granted:          true,
		Lock:             &lock,
		RemainingSeconds: lock.EstimatedSeconds,
		Message:          fmt.Sprintf("OFFLINE: provisional lock on %s::%s; teammates cannot see it until the server is reachable again", req.FilePath, sym),
	})
}

// releaseLock publishes the finished edit, then releases the lock. The change goes through the
// outbox, so it reaches teammates even if the connection fails right now.
func (d *Daemon) releaseLock(ctx context.Context, path, symbol, summary string) protocol.ReleaseLockResponse {
	if strings.TrimSpace(symbol) == "" {
		symbol = "*"
	}
	key := protocol.LockKey(path, symbol)
	req := protocol.ReleaseLockRequest{FilePath: path, SymbolName: symbol, Summary: summary}
	resp := protocol.ReleaseLockResponse{Released: true}

	connected := d.isServerConnected()
	if (connected || d.cfg.ServerURL == "") && !neverSync(path) && !d.repo().ignored([]string{path})[path] {
		d.syncMu.Lock()
		if patch, changed := d.preparePatch(path); changed {
			patch.SymbolName, patch.Summary = symbol, summary
			d.publish(patch)
			req.PatchID = patch.ID
			meta := patch.WithoutCode()
			resp.Patch = &meta
		}
		d.syncMu.Unlock()
	}

	var err error
	if connected {
		var srv protocol.ReleaseLockResponse
		if err = d.callServer(ctx, protocol.MsgReleaseLock, req, &srv); err == nil && !srv.Released {
			return srv
		}
	}
	d.dropOwnLocks(func(l protocol.SymbolLock) bool { return l.Key == key })
	if connected && err == nil {
		resp.Message = fmt.Sprintf("released lock on %s::%s and published the change", path, symbol)
	} else {
		resp.Message = fmt.Sprintf("released lock on %s::%s; the server is unreachable, so the change will be sent on reconnect", path, symbol)
	}
	return resp
}

// dropOwnLocks forgets this node's locks selected by match and has the files, whose changes
// were held back while they were locked, looked at again.
func (d *Daemon) dropOwnLocks(match func(protocol.SymbolLock) bool) int {
	var files []string
	d.mu.Lock()
	for k, l := range d.localLocks {
		if l.OwnerNodeID == d.nodeID && match(l) {
			delete(d.localLocks, k)
			files = append(files, l.FilePath)
		}
	}
	d.mu.Unlock()
	for _, f := range files {
		d.markDirty(f)
	}
	return len(files)
}

func (d *Daemon) respond(typ protocol.MessageType, reqID string, payload any) protocol.Envelope {
	env, err := protocol.NewEnvelope(typ, reqID, d.workspaceID(), d.nodeID, nil, payload)
	if err != nil {
		return d.ipcError(reqID, "internal", err.Error())
	}
	return env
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
			GitBranch:   d.gitBranchName,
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
		GitBranch:       d.gitBranchName,
		ServerConnected: d.ready,
		ActiveAgents:    peers,
		ActiveLocks:     locks,
		RecentChanges:   recent,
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

func (d *Daemon) ipcError(reqID, code, msg string) protocol.Envelope {
	env, _ := protocol.NewEnvelope(protocol.MsgError, reqID, d.workspaceID(), d.nodeID, nil, protocol.ErrorPayload{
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
