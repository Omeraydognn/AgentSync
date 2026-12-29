package server

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	DefaultLockTTL    = 120 * time.Second
	MaxLockTTL        = 600 * time.Second
	MaxPatchHistory   = 200
	DefaultIdleWsTTL  = 30 * time.Minute
)

type workspaceState struct {
	id           string
	clock        protocol.VectorClock
	peers        map[string]protocol.ActiveAgent
	locks        map[string]protocol.SymbolLock // keyed by protocol.LockKey
	patches      []protocol.PatchRecord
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
}

// WorkspaceSummary is returned by /api/v1/overview for the live dashboard.
type WorkspaceSummary struct {
	WorkspaceID   string                 `json:"workspace_id"`
	ActiveAgents  []protocol.ActiveAgent `json:"active_agents"`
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
		allowCodeSync: false,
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

func (m *LockManager) getOrCreateWorkspaceLocked(id string) *workspaceState {
	if id == "" {
		id = "default"
	}
	ws, ok := m.workspaces[id]
	if !ok {
		ws = &workspaceState{
			id:           id,
			clock:        protocol.NewVectorClock(),
			peers:        make(map[string]protocol.ActiveAgent),
			locks:        make(map[string]protocol.SymbolLock),
			lastActivity: m.nowFn(),
		}
		m.workspaces[id] = ws
	}
	ws.lastActivity = m.nowFn()
	return ws
}

// RegisterPeer registers or updates a daemon node in a workspace.
func (m *LockManager) RegisterPeer(req protocol.RegisterRequest, incoming protocol.VectorClock) protocol.RegisterResponse {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn()
	ws := m.getOrCreateWorkspaceLocked(req.WorkspaceID)
	ws.clock.Merge(incoming)
	ws.clock.Tick("server")

	dev := req.Developer
	if dev == "" {
		dev = "unknown"
	}
	agent := req.Agent
	if agent == "" {
		agent = "generic-agent"
	}

	ws.peers[req.NodeID] = protocol.ActiveAgent{
		NodeID:      req.NodeID,
		Developer:   dev,
		Agent:       agent,
		WorkspaceID: ws.id,
		GitBranch:   req.GitBranch,
		Hostname:    req.Hostname,
		ConnectedAt: now,
		LastSeen:    now,
	}

	return protocol.RegisterResponse{
		OK:          true,
		WorkspaceID: ws.id,
		NodeID:      req.NodeID,
		ActiveLocks: m.snapshotLocksLocked(ws),
		ActivePeers: m.snapshotPeersLocked(ws),
		Clock:       ws.clock.Clone(),
		Message:     fmt.Sprintf("registered %s (%s) in workspace %s", dev, agent, ws.id),
	}
}

// UnregisterPeer removes a peer and releases all locks it held, returning lock events to broadcast.
func (m *LockManager) UnregisterPeer(workspaceID, nodeID string) []protocol.LockEvent {
	m.mu.Lock()
	defer m.mu.Unlock()

	ws, ok := m.workspaces[workspaceID]
	if !ok {
		return nil
	}
	ws.lastActivity = m.nowFn()
	delete(ws.peers, nodeID)

	var events []protocol.LockEvent
	for key, lock := range ws.locks {
		if lock.OwnerNodeID == nodeID {
			delete(ws.locks, key)
			ws.clock.Tick("server")
			events = append(events, protocol.LockEvent{
				Action: "released",
				Lock:   lock,
			})
		}
	}
	return events
}

// Heartbeat updates peer liveness and extends TTLs for locks owned by nodeID.
func (m *LockManager) Heartbeat(workspaceID, nodeID string, incoming protocol.VectorClock) protocol.VectorClock {
	m.mu.Lock()
	defer m.mu.Unlock()

	now := m.nowFn()
	ws := m.getOrCreateWorkspaceLocked(workspaceID)
	ws.clock.Merge(incoming)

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
			ws.locks[key] = lock
		}
	}
	return ws.clock.Clone()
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
	ws.clock.Merge(incoming)
	ws.clock.Tick(nodeID)

	symbolName := req.SymbolName
	if symbolName == "" {
		symbolName = "*"
	}

	// Expire stale locks before checking conflicts.
	for k, existing := range ws.locks {
		if !existing.ExpiresAt.After(now) {
			delete(ws.locks, k)
			m.locksExpired.Add(1)
		}
	}

	// Check for conflicting locks held by other nodes.
	for _, existing := range ws.locks {
		if existing.OwnerNodeID == nodeID {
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

	dev := req.Developer
	agent := req.Agent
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

	key := protocol.LockKey(filePath, symbolName)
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
		Intent:           req.Intent,
		AcquiredAt:       now,
		ExpiresAt:        now.Add(ttl),
		EstimatedSeconds: int(ttl.Seconds()),
		Clock:            ws.clock.Clone(),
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
	ws.clock.Merge(incoming)
	ws.clock.Tick(nodeID)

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

	patch := &protocol.PatchRecord{
		ID:               newID("patch"),
		WorkspaceID:      ws.id,
		FilePath:         filePath,
		SymbolName:       symbolName,
		OwnerNodeID:      nodeID,
		Developer:        dev,
		Agent:            agent,
		Summary:          req.Summary,
		ContentHash:      req.ContentHash,
		EncryptedPayload: req.EncryptedPayload,
		Timestamp:        now,
		Clock:            ws.clock.Clone(),
	}
	if m.allowCodeSync {
		patch.UnifiedDiff = req.UnifiedDiff
		patch.Content = req.Content
		patch.SymbolPatches = req.SymbolPatches
	}
	ws.patches = append(ws.patches, *patch)
	if len(ws.patches) > MaxPatchHistory {
		ws.patches = ws.patches[len(ws.patches)-MaxPatchHistory:]
	}
	m.patchesRelayed.Add(1)

	return protocol.ReleaseLockResponse{
		Released: true,
		Patch:    patch,
		Message:  fmt.Sprintf("released lock on %s::%s and published patch", filePath, symbolName),
	}, lockEv, patch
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

// RecordPatch stores an observed patch (e.g. from fsnotify without explicit lock release).
func (m *LockManager) RecordPatch(workspaceID string, patch protocol.PatchRecord) (protocol.PatchRecord, error) {
	safePath, err := protocol.SafeRelativePath(patch.FilePath)
	if err != nil {
		return protocol.PatchRecord{}, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	ws := m.getOrCreateWorkspaceLocked(workspaceID)
	ws.clock.Merge(patch.Clock)
	ws.clock.Tick(patch.OwnerNodeID)
	if patch.ID == "" {
		patch.ID = newID("patch")
	}
	patch.WorkspaceID = ws.id
	patch.FilePath = safePath
	if patch.Timestamp.IsZero() {
		patch.Timestamp = m.nowFn()
	}
	patch.Clock = ws.clock.Clone()

	if !m.allowCodeSync {
		patch.Content = ""
		patch.UnifiedDiff = ""
		patch.SymbolPatches = nil
	}
	ws.patches = append(ws.patches, patch)
	if len(ws.patches) > MaxPatchHistory {
		ws.patches = ws.patches[len(ws.patches)-MaxPatchHistory:]
	}
	m.patchesRelayed.Add(1)
	return patch, nil
}

// Pulse returns the current active agents, locks, and recent changes for a workspace.
func (m *LockManager) Pulse(workspaceID string) protocol.PulseResponse {
	m.mu.Lock()
	defer m.mu.Unlock()

	ws := m.getOrCreateWorkspaceLocked(workspaceID)
	recent := ws.patches
	if len(recent) > 20 {
		recent = recent[len(recent)-20:]
	}
	recentCopy := make([]protocol.PatchRecord, len(recent))
	copy(recentCopy, recent)

	return protocol.PulseResponse{
		WorkspaceID:     ws.id,
		ServerConnected: true,
		ActiveAgents:    m.snapshotPeersLocked(ws),
		ActiveLocks:     m.snapshotLocksLocked(ws),
		RecentChanges:   recentCopy,
		Clock:           ws.clock.Clone(),
	}
}

// PeerContext returns recent patches and active locks for a specific file.
func (m *LockManager) PeerContext(workspaceID, filePath string, limit int) protocol.PeerContextResponse {
	m.mu.Lock()
	defer m.mu.Unlock()

	if limit <= 0 {
		limit = 10
	}
	norm := protocol.NormalizeFilePath(filePath)
	ws := m.getOrCreateWorkspaceLocked(workspaceID)

	var locks []protocol.SymbolLock
	for _, l := range ws.locks {
		if l.FilePath == norm {
			locks = append(locks, l)
		}
	}

	var patches []protocol.PatchRecord
	for i := len(ws.patches) - 1; i >= 0 && len(patches) < limit; i-- {
		if ws.patches[i].FilePath == norm {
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
	}
}

// Overview returns all active workspaces for the live web dashboard.
func (m *LockManager) Overview() []WorkspaceSummary {
	m.mu.Lock()
	defer m.mu.Unlock()

	out := make([]WorkspaceSummary, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		recent := ws.patches
		if len(recent) > 10 {
			recent = recent[len(recent)-10:]
		}
		recentCopy := make([]protocol.PatchRecord, len(recent))
		copy(recentCopy, recent)
		out = append(out, WorkspaceSummary{
			WorkspaceID:   ws.id,
			ActiveAgents:  m.snapshotPeersLocked(ws),
			ActiveLocks:   m.snapshotLocksLocked(ws),
			RecentChanges: recentCopy,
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
	sort.Slice(out, func(i, j int) bool { return out[i].NodeID < out[j].NodeID })
	return out
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "-" + hex.EncodeToString(b[:])
}
