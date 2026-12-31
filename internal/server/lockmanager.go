package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	DefaultLockTTL   = 120 * time.Second
	MaxLockTTL       = 600 * time.Second
	DefaultIdleWsTTL = 30 * time.Minute

	// MaxPatchHistory and maxHistoryBytes bound the per-room change log kept for replay.
	MaxPatchHistory = 1000
	maxHistoryBytes = 16 << 20
	// DefaultHistoryBudget bounds the change logs of all rooms together.
	DefaultHistoryBudget = 128 << 20

	// disconnectGrace keeps a node's locks briefly after its connection drops, so a short
	// network interruption does not hand its work to somebody else.
	disconnectGrace = 30 * time.Second

	maxLocksPerNode   = 200
	maxWorkspaces     = 20000
	maxPeersInPayload = 100
	maxNameBytes      = 256
	maxTextBytes      = 4096
)

type workspaceState struct {
	id           string
	clock        protocol.VectorClock
	peers        map[string]protocol.ActiveAgent
	locks        map[string]protocol.SymbolLock // keyed by protocol.LockKey
	patches      []protocol.PatchRecord
	patchBytes   int
	epoch        string
	seq          uint64 // sequence number of the newest patch
	lastActivity time.Time
}

// MetricsSnapshot holds point-in-time server observability metrics.
type MetricsSnapshot struct {
	ActiveWorkspaces int    `json:"active_workspaces"`
	ActivePeers      int    `json:"active_peers"`
	ActiveLocks      int    `json:"active_locks"`
	LocksGranted     uint64 `json:"locks_granted_total"`
	LocksDenied      uint64 `json:"locks_denied_total"`
	LocksExpired     uint64 `json:"locks_expired_total"`
	PatchesRelayed   uint64 `json:"patches_relayed_total"`
	HistoryBytes     int    `json:"history_bytes"`
}

// WorkspaceSummary is returned by /api/v1/overview for the live dashboard.
type WorkspaceSummary struct {
	WorkspaceID   string                 `json:"workspace_id"`
	ActiveAgents  []protocol.ActiveAgent `json:"active_agents"`
	TotalAgents   int                    `json:"total_agents"`
	ActiveLocks   []protocol.SymbolLock  `json:"active_locks"`
	RecentChanges []protocol.PatchRecord `json:"recent_changes"`
}

// LockManager manages distributed symbol locks, vector clocks, peer liveness,
// idle workspace GC, and patch/intent history across workspaces.
type LockManager struct {
	mu            sync.Mutex
	workspaces    map[string]*workspaceState
	defaultTTL    time.Duration
	idleWsTTL     time.Duration
	allowCodeSync bool
	historyBudget int
	historyBytes  int
	nowFn         func() time.Time

	locksGranted   atomic.Uint64
	locksDenied    atomic.Uint64
	locksExpired   atomic.Uint64
	patchesRelayed atomic.Uint64
}

// NewLockManager creates a new LockManager with the given default lock TTL.
// By default allowCodeSync is false (Zero-Code / Metadata-Only mode).
func NewLockManager(defaultTTL time.Duration) *LockManager {
	if defaultTTL <= 0 {
		defaultTTL = DefaultLockTTL
	}
	return &LockManager{
		workspaces:    make(map[string]*workspaceState),
		defaultTTL:    defaultTTL,
		idleWsTTL:     DefaultIdleWsTTL,
		historyBudget: DefaultHistoryBudget,
		nowFn:         func() time.Time { return time.Now().UTC() },
	}
}

// SetAllowCodeSync controls whether raw file content / diffs may be relayed.
// Keeping this false enforces strict Zero-Code / Metadata-Only coordination.
func (m *LockManager) SetAllowCodeSync(allow bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.allowCodeSync = allow
}

// SetHistoryBudget limits the memory used by the change logs of all rooms together.
func (m *LockManager) SetHistoryBudget(bytes int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.historyBudget = bytes
}

func (m *LockManager) getOrCreateWorkspaceLocked(id string) *workspaceState {
	ws, ok := m.workspaces[id]
	if !ok {
		ws = &workspaceState{
			id:    id,
			clock: protocol.NewVectorClock(),
			peers: make(map[string]protocol.ActiveAgent),
			locks: make(map[string]protocol.SymbolLock),
			epoch: newID("epoch"),
		}
		m.workspaces[id] = ws
	}
	ws.lastActivity = m.nowFn()
	return ws
}

// messageClock is the slice of the room clock sent with a message: the entries of the server
// and of the node that caused it. Sending every member's entry with every message would make
// traffic grow with the square of the room size.
func (ws *workspaceState) messageClock(nodeID string) protocol.VectorClock {
	c := protocol.VectorClock{"server": ws.clock["server"]}
	if nodeID != "" {
		c[nodeID] = ws.clock[nodeID]
	}
	return c
}

// observe merges the sender's own entry of an incoming clock and advances it.
func (ws *workspaceState) observe(nodeID string, incoming protocol.VectorClock) {
	if ts := incoming[nodeID]; ts > ws.clock[nodeID] {
		ws.clock[nodeID] = ts
	}
	ws.clock.Tick(nodeID)
}

// clip shortens untrusted display text.
func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return strings.ToValidUTF8(s[:max], "")
}

// RegisterPeer registers or updates a daemon node in a room. It returns the room snapshot and
// the changes made since the node's last known position, oldest first.
func (m *LockManager) RegisterPeer(req protocol.RegisterRequest, incoming protocol.VectorClock) (protocol.RegisterResponse, []protocol.PatchRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if req.NodeID == "" || len(req.NodeID) > maxNameBytes || req.NodeID == "server" {
		return protocol.RegisterResponse{}, nil, fmt.Errorf("invalid node_id")
	}
	if req.WorkspaceID == "" || len(req.WorkspaceID) > maxNameBytes*2 {
		return protocol.RegisterResponse{}, nil, fmt.Errorf("invalid workspace_id")
	}
	if _, exists := m.workspaces[req.WorkspaceID]; !exists && len(m.workspaces) >= maxWorkspaces {
		return protocol.RegisterResponse{}, nil, fmt.Errorf("server room limit reached")
	}

	now := m.nowFn()
	ws := m.getOrCreateWorkspaceLocked(req.WorkspaceID)
	ws.observe(req.NodeID, incoming)
	ws.clock.Tick("server")

	dev := clip(req.Developer, maxNameBytes)
	if dev == "" {
		dev = "unknown"
	}
	agent := clip(req.Agent, maxNameBytes)
	if agent == "" {
		agent = "generic-agent"
	}

	ws.peers[req.NodeID] = protocol.ActiveAgent{
		NodeID:      req.NodeID,
		Developer:   dev,
		Agent:       agent,
		WorkspaceID: ws.id,
		GitBranch:   clip(req.GitBranch, maxNameBytes),
		Hostname:    clip(req.Hostname, maxNameBytes),
		ConnectedAt: now,
		LastSeen:    now,
		Protocol:    req.Protocol,
	}

	// Work out what the node missed. seq numbers are consecutive, so the log covers
	// (first-1, ws.seq].
	since, gap := req.LastSeq, false
	if req.Epoch != "" && req.Epoch != ws.epoch {
		since, gap = 0, true
	}
	first := ws.seq + 1
	if len(ws.patches) > 0 {
		first = ws.patches[0].Seq
	}
	if since+1 < first {
		gap = gap || req.Epoch != "" || first > 1
		since = first - 1
	}
	var missed []protocol.PatchRecord
	if since < ws.seq && req.Protocol >= protocol.SyncProtocol {
		missed = append(missed, ws.patches[since-(first-1):]...)
	}

	return protocol.RegisterResponse{
		OK:          true,
		WorkspaceID: ws.id,
		NodeID:      req.NodeID,
		ActiveLocks: m.snapshotLocksLocked(ws),
		ActivePeers: m.snapshotPeersLocked(ws),
		TotalPeers:  len(ws.peers),
		Clock:       ws.messageClock(req.NodeID),
		Message:     fmt.Sprintf("registered %s (%s) in workspace %s", dev, agent, ws.id),
		Epoch:       ws.epoch,
		HistoryGap:  gap,
		Activity:    true,
	}, missed, nil
}

// UnregisterPeer removes a peer. With graceful set its locks are released at once and the
// matching events returned; otherwise they expire after a short grace period unless the node
// comes back.
func (m *LockManager) UnregisterPeer(workspaceID, nodeID string, graceful bool) []protocol.LockEvent {
	m.mu.Lock()
	defer m.mu.Unlock()

	ws, ok := m.workspaces[workspaceID]
	if !ok {
		return nil
	}
	now := m.nowFn()
	ws.lastActivity = now
	delete(ws.peers, nodeID)
	delete(ws.clock, nodeID)

	var events []protocol.LockEvent
	for key, lock := range ws.locks {
		if lock.OwnerNodeID != nodeID {
			continue
		}
		if graceful {
			delete(ws.locks, key)
			ws.clock.Tick("server")
			events = append(events, protocol.LockEvent{Action: "released", Lock: lock})
		} else if limit := now.Add(disconnectGrace); lock.ExpiresAt.After(limit) {
			lock.ExpiresAt = limit
			ws.locks[key] = lock
		}
	}
	return events
}

// Heartbeat updates peer liveness and extends TTLs for locks owned by nodeID. A lock is never
// extended past MaxLockTTL after it was acquired: the daemon keeps sending heartbeats even if
// the agent that took the lock has crashed or forgotten it.
func (m *LockManager) Heartbeat(workspaceID, nodeID string, incoming protocol.VectorClock) protocol.VectorClock {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn()
	ws := m.getOrCreateWorkspaceLocked(workspaceID)
	ws.observe(nodeID, incoming)

	if peer, ok := ws.peers[nodeID]; ok {
		peer.LastSeen = now
		ws.peers[nodeID] = peer
	}

	for key, lock := range ws.locks {
		if lock.OwnerNodeID == nodeID {
			ttl := time.Duration(lock.EstimatedSeconds) * time.Second
			if ttl <= 0 {
				ttl = m.defaultTTL
			}
			lock.ExpiresAt = now.Add(ttl)
			if limit := lock.AcquiredAt.Add(MaxLockTTL); lock.ExpiresAt.After(limit) {
				lock.ExpiresAt = limit
			}
			ws.locks[key] = lock
		}
	}
	return ws.messageClock(nodeID)
}

// AcquireLock attempts to grant a distributed file/symbol lock to nodeID.
func (m *LockManager) AcquireLock(workspaceID, nodeID string, req protocol.AcquireLockRequest, incoming protocol.VectorClock) (protocol.AcquireLockResponse, *protocol.LockEvent) {
	filePath, err := protocol.SafeRelativePath(req.FilePath)
	if err != nil {
		m.locksDenied.Add(1)
		return protocol.AcquireLockResponse{Granted: false, Message: err.Error()}, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn()
	ws := m.getOrCreateWorkspaceLocked(workspaceID)
	ws.observe(nodeID, incoming)

	symbolName := req.SymbolName
	if symbolName == "" {
		symbolName = "*"
	}

	symbolName = clip(symbolName, maxNameBytes)

	owned := 0
	for _, existing := range ws.locks {
		if existing.OwnerNodeID == nodeID {
			owned++
		}
	}
	key := protocol.LockKey(filePath, symbolName)
	if held, ok := ws.locks[key]; owned >= maxLocksPerNode && (!ok || held.OwnerNodeID != nodeID) {
		m.locksDenied.Add(1)
		return protocol.AcquireLockResponse{Message: fmt.Sprintf("this machine already holds %d locks; release some first", owned)}, nil
	}

	// Check for conflicting locks held by other nodes.
	for _, existing := range ws.locks {
		if existing.OwnerNodeID == nodeID || !existing.ExpiresAt.After(now) {
			continue
		}
		if protocol.LocksConflict(existing.FilePath, existing.SymbolName, filePath, symbolName) {
			m.locksDenied.Add(1)
			rem := existing.RemainingSeconds(now)
			blocking := existing
			return protocol.AcquireLockResponse{
				Granted:          false,
				BlockingLock:     &blocking,
				RemainingSeconds: rem,
				Message: fmt.Sprintf(
					"LOCKED by %s (%s) on %s::%s — intent: %q (est. %ds remaining)",
					existing.Developer, existing.Agent, existing.FilePath, existing.SymbolName, existing.Intent, rem,
				),
			}, nil
		}
	}

	ttl := m.defaultTTL
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
		if ttl > MaxLockTTL {
			ttl = MaxLockTTL
		}
	}

	dev := clip(req.Developer, maxNameBytes)
	agent := clip(req.Agent, maxNameBytes)
	if peer, ok := ws.peers[nodeID]; ok {
		if dev == "" {
			dev = peer.Developer
		}
		if agent == "" {
			agent = peer.Agent
		}
		peer.LastSeen = now
		ws.peers[nodeID] = peer
	}
	if dev == "" {
		dev = "unknown"
	}
	if agent == "" {
		agent = "generic-agent"
	}

	lockID := newID("lock")
	if existing, ok := ws.locks[key]; ok && existing.OwnerNodeID == nodeID {
		lockID = existing.ID
	}

	lock := protocol.SymbolLock{
		ID:               lockID,
		Key:              key,
		WorkspaceID:      ws.id,
		FilePath:         filePath,
		SymbolName:       symbolName,
		OwnerNodeID:      nodeID,
		Developer:        dev,
		Agent:            agent,
		Intent:           clip(req.Intent, maxTextBytes),
		AcquiredAt:       now,
		ExpiresAt:        now.Add(ttl),
		EstimatedSeconds: int(ttl.Seconds()),
		Clock:            ws.messageClock(nodeID),
	}
	ws.locks[key] = lock
	m.locksGranted.Add(1)

	ev := &protocol.LockEvent{
		Action: "acquired",
		Lock:   lock,
	}
	return protocol.AcquireLockResponse{
		Granted:          true,
		Lock:             &lock,
		RemainingSeconds: int(ttl.Seconds()),
		Message:          fmt.Sprintf("acquired lock on %s::%s", filePath, symbolName),
	}, ev
}

// ReleaseLock releases a lock held by nodeID and publishes a PatchRecord.
func (m *LockManager) ReleaseLock(workspaceID, nodeID string, req protocol.ReleaseLockRequest, incoming protocol.VectorClock) (protocol.ReleaseLockResponse, *protocol.LockEvent, *protocol.PatchRecord) {
	filePath, err := protocol.SafeRelativePath(req.FilePath)
	if err != nil {
		return protocol.ReleaseLockResponse{Released: false, Message: err.Error()}, nil, nil
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn()
	ws := m.getOrCreateWorkspaceLocked(workspaceID)
	ws.observe(nodeID, incoming)

	symbolName := req.SymbolName
	if symbolName == "" {
		symbolName = "*"
	}
	key := protocol.LockKey(filePath, symbolName)

	var lockEv *protocol.LockEvent
	dev := "unknown"
	agent := "generic-agent"
	if peer, ok := ws.peers[nodeID]; ok {
		dev = peer.Developer
		agent = peer.Agent
		peer.LastSeen = now
		ws.peers[nodeID] = peer
	}

	if existing, ok := ws.locks[key]; ok {
		if existing.OwnerNodeID != nodeID {
			return protocol.ReleaseLockResponse{
				Released: false,
				Message:  fmt.Sprintf("cannot release lock owned by %s (%s)", existing.Developer, existing.Agent),
			}, nil, nil
		}
		delete(ws.locks, key)
		lockEv = &protocol.LockEvent{
			Action: "released",
			Lock:   existing,
		}
	}

	if req.PatchID != "" {
		return protocol.ReleaseLockResponse{
			Released: true,
			Message:  fmt.Sprintf("released lock on %s::%s and published patch", filePath, symbolName),
		}, lockEv, nil
	}

	patch := protocol.PatchRecord{
		FilePath:         filePath,
		SymbolName:       symbolName,
		Summary:          req.Summary,
		ContentHash:      req.ContentHash,
		EncryptedPayload: req.EncryptedPayload,
		UnifiedDiff:      req.UnifiedDiff,
		Content:          req.Content,
		SymbolPatches:    req.SymbolPatches,
		Developer:        dev,
		Agent:            agent,
	}
	saved, _ := m.appendPatchLocked(ws, nodeID, patch)
	resp := protocol.ReleaseLockResponse{
		Released: true,
		Message:  fmt.Sprintf("released lock on %s::%s and published patch", filePath, symbolName),
	}
	meta := saved.WithoutCode()
	resp.Patch = &meta
	return resp, lockEv, &saved
}

// appendPatchLocked gives patch its place in the room's order and stores it for replay.
// Identity fields always come from the connection, never from the message. A patch whose ID
// is already in the log (a retry after a lost acknowledgement) is not added again.
func (m *LockManager) appendPatchLocked(ws *workspaceState, nodeID string, patch protocol.PatchRecord) (saved protocol.PatchRecord, isNew bool) {
	if patch.ID == "" || len(patch.ID) > maxNameBytes {
		patch.ID = newID("patch")
	}
	for i := len(ws.patches) - 1; i >= 0; i-- {
		if ws.patches[i].ID == patch.ID && ws.patches[i].OwnerNodeID == nodeID {
			return ws.patches[i], false
		}
	}
	if peer, ok := ws.peers[nodeID]; ok {
		patch.Developer, patch.Agent = peer.Developer, peer.Agent
	}
	ws.seq++
	patch.Seq = ws.seq
	patch.WorkspaceID = ws.id
	patch.OwnerNodeID = nodeID
	patch.SymbolName = clip(patch.SymbolName, maxTextBytes)
	patch.Summary = clip(patch.Summary, maxTextBytes)
	patch.Timestamp = m.nowFn()
	patch.Clock = ws.messageClock(nodeID)
	if !m.allowCodeSync {
		encrypted, deleted := patch.EncryptedPayload, patch.Deleted
		patch = patch.WithoutCode()
		patch.EncryptedPayload, patch.Deleted = encrypted, deleted
	}

	ws.patches = append(ws.patches, patch)
	ws.patchBytes += patchSize(patch)
	m.historyBytes += patchSize(patch)
	drop := 0
	for drop < len(ws.patches) && (len(ws.patches)-drop > MaxPatchHistory ||
		ws.patchBytes > maxHistoryBytes || m.historyBytes > m.historyBudget) {
		size := patchSize(ws.patches[drop])
		ws.patchBytes -= size
		m.historyBytes -= size
		ws.patches[drop] = protocol.PatchRecord{} // let the payload be collected
		drop++
	}
	ws.patches = ws.patches[drop:]
	m.patchesRelayed.Add(1)
	return patch, true
}

// patchSize estimates the memory a stored patch occupies.
func patchSize(p protocol.PatchRecord) int {
	n := 512 + len(p.EncryptedPayload) + len(p.Content) + len(p.UnifiedDiff) + len(p.Summary) + len(p.SymbolName)
	for _, sp := range p.SymbolPatches {
		n += len(sp.NewSource)
	}
	if b := p.Bundle; b != nil {
		n += len(b.Content) + len(b.Binary) + len(b.UnifiedDiff)
		if b.Base != nil {
			n += len(*b.Base)
		}
		for _, sp := range b.SymbolPatches {
			n += len(sp.NewSource)
		}
	}
	return n
}

// ForceUnlock releases locks owned by nodeID (or a specific file/symbol owned by nodeID).
func (m *LockManager) ForceUnlock(workspaceID, nodeID string, req protocol.ForceUnlockRequest) (protocol.ForceUnlockResponse, []protocol.LockEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ws, ok := m.workspaces[workspaceID]
	if !ok {
		return protocol.ForceUnlockResponse{ReleasedCount: 0, Message: "workspace not found"}, nil
	}

	var events []protocol.LockEvent
	targetKey := ""
	if req.FilePath != "" {
		if safe, err := protocol.SafeRelativePath(req.FilePath); err == nil {
			targetKey = protocol.LockKey(safe, req.SymbolName)
		}
	}

	for key, lock := range ws.locks {
		if lock.OwnerNodeID != nodeID {
			continue
		}
		if targetKey != "" && key != targetKey {
			continue
		}
		delete(ws.locks, key)
		ws.clock.Tick("server")
		events = append(events, protocol.LockEvent{Action: "released", Lock: lock})
	}

	return protocol.ForceUnlockResponse{
		ReleasedCount: len(events),
		Message:       fmt.Sprintf("force-unlocked %d lock(s)", len(events)),
	}, events
}

// RecordPatch stores a change made without an explicit lock release. isNew is false when the
// patch was already recorded.
func (m *LockManager) RecordPatch(workspaceID, nodeID string, patch protocol.PatchRecord) (saved protocol.PatchRecord, isNew bool, err error) {
	safePath, err := protocol.SafeRelativePath(patch.FilePath)
	if err != nil {
		return protocol.PatchRecord{}, false, err
	}
	patch.FilePath = safePath

	m.mu.Lock()
	defer m.mu.Unlock()
	ws := m.getOrCreateWorkspaceLocked(workspaceID)
	ws.observe(nodeID, patch.Clock)
	saved, isNew = m.appendPatchLocked(ws, nodeID, patch)
	return saved, isNew, nil
}

// recentMetadata returns the newest n patches without any code.
func recentMetadata(ws *workspaceState, n int) []protocol.PatchRecord {
	recent := ws.patches[max(0, len(ws.patches)-n):]
	out := make([]protocol.PatchRecord, len(recent))
	for i, p := range recent {
		out[i] = p.WithoutCode()
	}
	return out
}

// Pulse returns the current active agents, locks, and recent changes for a workspace.
// Looking at an unknown workspace does not create it.
func (m *LockManager) Pulse(workspaceID string) protocol.PulseResponse {
	m.mu.Lock()
	defer m.mu.Unlock()

	ws, ok := m.workspaces[workspaceID]
	if !ok {
		return protocol.PulseResponse{WorkspaceID: workspaceID, ServerConnected: true}
	}
	return protocol.PulseResponse{
		WorkspaceID:     ws.id,
		ServerConnected: true,
		ActiveAgents:    m.snapshotPeersLocked(ws),
		TotalAgents:     len(ws.peers),
		ActiveLocks:     m.snapshotLocksLocked(ws),
		RecentChanges:   recentMetadata(ws, 20),
		Clock:           ws.messageClock(""),
		OutdatedPeers:   outdatedPeers(ws),
	}
}

// outdatedPeers names up to ten members whose AgentSync is too old to exchange code with the
// others.
func outdatedPeers(ws *workspaceState) []string {
	var names []string
	for _, p := range ws.peers {
		if p.Protocol < protocol.SyncProtocol {
			names = append(names, p.Developer)
		}
	}
	sort.Strings(names)
	names = slices.Compact(names)
	return names[:min(len(names), 10)]
}

// PeerContext returns recent patches and active locks for a specific file.
func (m *LockManager) PeerContext(workspaceID, filePath string, limit int) protocol.PeerContextResponse {
	m.mu.Lock()
	defer m.mu.Unlock()

	if limit <= 0 {
		limit = 10
	}
	limit = min(limit, 50)
	norm := protocol.NormalizeFilePath(filePath)
	ws, ok := m.workspaces[workspaceID]
	if !ok {
		return protocol.PeerContextResponse{FilePath: norm}
	}

	var locks []protocol.SymbolLock
	for _, l := range ws.locks {
		if l.FilePath == norm {
			locks = append(locks, l)
		}
	}

	// Keep the reply well below the WebSocket message limit.
	var patches []protocol.PatchRecord
	size := 0
	for i := len(ws.patches) - 1; i >= 0 && len(patches) < limit; i-- {
		if ws.patches[i].FilePath == norm {
			if size += patchSize(ws.patches[i]); size > maxWSMessageBytes*3/4 {
				break
			}
			patches = append(patches, ws.patches[i])
		}
	}
	for i, j := 0, len(patches)-1; i < j; i, j = i+1, j-1 {
		patches[i], patches[j] = patches[j], patches[i]
	}

	return protocol.PeerContextResponse{
		FilePath:      norm,
		ActiveLocks:   locks,
		RecentPatches: patches,
	}
}

// SweepExpired removes all expired locks and garbage-collects idle empty workspaces.
func (m *LockManager) SweepExpired(now time.Time) map[string][]protocol.LockEvent {
	m.mu.Lock()
	defer m.mu.Unlock()

	expired := make(map[string][]protocol.LockEvent)
	for wsID, ws := range m.workspaces {
		for key, lock := range ws.locks {
			if !lock.ExpiresAt.After(now) {
				delete(ws.locks, key)
				ws.clock.Tick("server")
				m.locksExpired.Add(1)
				expired[wsID] = append(expired[wsID], protocol.LockEvent{
					Action: "expired",
					Lock:   lock,
				})
			}
		}
		// Garbage-collect empty idle workspaces to prevent unbounded memory growth.
		if len(ws.peers) == 0 && len(ws.locks) == 0 && now.Sub(ws.lastActivity) > m.idleWsTTL {
			m.historyBytes -= ws.patchBytes
			delete(m.workspaces, wsID)
		}
	}
	return expired
}

// Metrics returns a point-in-time observability snapshot.
func (m *LockManager) Metrics() MetricsSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	peers := 0
	locks := 0
	for _, ws := range m.workspaces {
		peers += len(ws.peers)
		locks += len(ws.locks)
	}
	return MetricsSnapshot{
		ActiveWorkspaces: len(m.workspaces),
		ActivePeers:      peers,
		ActiveLocks:      locks,
		LocksGranted:     m.locksGranted.Load(),
		LocksDenied:      m.locksDenied.Load(),
		LocksExpired:     m.locksExpired.Load(),
		PatchesRelayed:   m.patchesRelayed.Load(),
		HistoryBytes:     m.historyBytes,
	}
}

// Overview returns workspaces for the live web dashboard: the named one, or all if only is "".
func (m *LockManager) Overview(only string) []WorkspaceSummary {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := []WorkspaceSummary{}
	for id, ws := range m.workspaces {
		if only != "" && id != only {
			continue
		}
		out = append(out, WorkspaceSummary{
			WorkspaceID:   ws.id,
			ActiveAgents:  m.snapshotPeersLocked(ws),
			TotalAgents:   len(ws.peers),
			ActiveLocks:   m.snapshotLocksLocked(ws),
			RecentChanges: recentMetadata(ws, 10),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].WorkspaceID < out[j].WorkspaceID })
	return out
}

func (m *LockManager) snapshotLocksLocked(ws *workspaceState) []protocol.SymbolLock {
	out := make([]protocol.SymbolLock, 0, len(ws.locks))
	for _, l := range ws.locks {
		out = append(out, l)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// snapshotPeersLocked lists the peers of a room, lock holders first, capped so that replies
// stay small in rooms with hundreds of people.
func (m *LockManager) snapshotPeersLocked(ws *workspaceState) []protocol.ActiveAgent {
	locksByNode := make(map[string][]protocol.SymbolLock)
	for _, l := range ws.locks {
		locksByNode[l.OwnerNodeID] = append(locksByNode[l.OwnerNodeID], l)
	}

	out := make([]protocol.ActiveAgent, 0, len(ws.peers))
	for _, p := range ws.peers {
		p.ActiveLocks = locksByNode[p.NodeID]
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := len(out[i].ActiveLocks) > 0, len(out[j].ActiveLocks) > 0; a != b {
			return a
		}
		return out[i].NodeID < out[j].NodeID
	})
	return out[:min(len(out), maxPeersInPayload)]
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}
