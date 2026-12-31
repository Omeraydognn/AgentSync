package protocol

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// MessageType identifies the wire message kind for both Daemon<->Server (WebSocket)
// and MCP<->Daemon (Unix Socket / Loopback IPC) protocols.
type MessageType string

const (
	MsgRegister            MessageType = "register"
	MsgRegisterAck         MessageType = "register_ack"
	MsgHeartbeat           MessageType = "heartbeat"
	MsgHeartbeatAck        MessageType = "heartbeat_ack"
	MsgAcquireLock         MessageType = "acquire_lock"
	MsgAcquireLockResp     MessageType = "acquire_lock_resp"
	MsgReleaseLock         MessageType = "release_lock"
	MsgReleaseLockResp     MessageType = "release_lock_resp"
	MsgForceUnlock         MessageType = "force_unlock"
	MsgForceUnlockResp     MessageType = "force_unlock_resp"
	MsgLockEvent           MessageType = "lock_event"
	MsgPulseReq            MessageType = "pulse_req"
	MsgPulseResp           MessageType = "pulse_resp"
	MsgPatchBroadcast      MessageType = "patch_broadcast"
	MsgPatchAck            MessageType = "patch_ack"
	MsgSyncReady           MessageType = "sync_ready"
	MsgPeerContextReq      MessageType = "peer_context_req"
	MsgPeerContextResp     MessageType = "peer_context_resp"
	MsgResolveConflict     MessageType = "resolve_conflict"
	MsgResolveConflictResp MessageType = "resolve_conflict_resp"
	MsgStatusReq           MessageType = "status_req"
	MsgStatusResp          MessageType = "status_resp"
	MsgShutdown            MessageType = "shutdown"
	MsgShutdownResp        MessageType = "shutdown_resp"
	MsgShadowAlert         MessageType = "shadow_alert"
	MsgError               MessageType = "error"
	MsgActivity            MessageType = "activity"
	MsgActivityReq         MessageType = "activity_req"
	MsgActivityResp        MessageType = "activity_resp"
	MsgActivityReport      MessageType = "activity_report"
	MsgActivityShare       MessageType = "activity_share"
	MsgActivityShareResp   MessageType = "activity_share_resp"
	MsgTeamReq             MessageType = "team_req"
	MsgTeamResp            MessageType = "team_resp"
)

// Envelope wraps every JSON message sent over WebSocket or local IPC.
type Envelope struct {
	Type        MessageType     `json:"type"`
	RequestID   string          `json:"request_id,omitempty"`
	WorkspaceID string          `json:"workspace_id,omitempty"`
	NodeID      string          `json:"node_id,omitempty"`
	Clock       VectorClock     `json:"clock,omitempty"`
	Timestamp   time.Time       `json:"timestamp"`
	Payload     json.RawMessage `json:"payload,omitempty"`
}

// NewEnvelope marshals payload into an Envelope.
func NewEnvelope(msgType MessageType, reqID, workspaceID, nodeID string, clock VectorClock, payload any) (Envelope, error) {
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return Envelope{}, err
		}
		raw = b
	}
	return Envelope{
		Type:        msgType,
		RequestID:   reqID,
		WorkspaceID: workspaceID,
		NodeID:      nodeID,
		Clock:       clock.Clone(),
		Timestamp:   time.Now().UTC(),
		Payload:     raw,
	}, nil
}

// DecodePayload unmarshals the envelope payload into dst.
func (e Envelope) DecodePayload(dst any) error {
	if len(e.Payload) == 0 {
		return nil
	}
	return json.Unmarshal(e.Payload, dst)
}

// NormalizeFilePath converts OS-specific separators to slash-separated relative paths.
func NormalizeFilePath(p string) string {
	trimmed := strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	clean := filepath.ToSlash(filepath.Clean(trimmed))
	clean = strings.TrimPrefix(clean, "./")
	return clean
}

// SafeRelativePath validates that a file path is a safe workspace-relative path
// with no path traversal (".."), no absolute root, and no null bytes.
func SafeRelativePath(p string) (string, error) {
	if strings.ContainsRune(p, '\x00') {
		return "", fmt.Errorf("invalid file path: contains null byte")
	}
	raw := strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if raw == "" {
		return "", fmt.Errorf("file path cannot be empty")
	}
	if strings.HasPrefix(raw, "/") || (len(raw) >= 2 && raw[1] == ':') {
		return "", fmt.Errorf("file path must be relative to workspace root: %q", p)
	}
	clean := NormalizeFilePath(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
		return "", fmt.Errorf("path traversal rejected: %q", p)
	}
	if len(clean) > MaxPathBytes {
		return "", fmt.Errorf("file path longer than %d bytes", MaxPathBytes)
	}
	// Check every component, case-insensitively and ignoring trailing dots and spaces:
	// macOS and Windows resolve ".GIT/hooks" and ".git./hooks" to the real .git directory.
	for _, part := range strings.Split(clean, "/") {
		switch strings.ToLower(strings.TrimRight(part, ". ")) {
		case ".git", "git~1", ".agentsync":
			return "", fmt.Errorf("protected internal path rejected: %q", p)
		}
	}
	return clean, nil
}

// SyncProtocol is the current sync protocol version. Version 2 added base hashes, ordered
// replay and acknowledgements; older nodes would misapply replayed history, so they get none.
const SyncProtocol = 2

// MaxPathBytes bounds file paths accepted from the network.
const MaxPathBytes = 1024

// LockKey returns a canonical lock identifier for a file and optional AST symbol.
// An empty symbolName represents a whole-file lock ("*").
func LockKey(filePath, symbolName string) string {
	fp := NormalizeFilePath(filePath)
	sym := strings.TrimSpace(symbolName)
	if sym == "" {
		sym = "*"
	}
	return fp + "::" + sym
}

// LocksConflict returns true when two lock targets overlap:
// - same file & same symbol
// - same file & either target is a whole-file lock ("*")
func LocksConflict(fileA, symA, fileB, symB string) bool {
	if NormalizeFilePath(fileA) != NormalizeFilePath(fileB) {
		return false
	}
	a := strings.TrimSpace(symA)
	b := strings.TrimSpace(symB)
	if a == "" || a == "*" || b == "" || b == "*" {
		return true
	}
	return a == b
}

// RegisterRequest registers a local daemon with the central coordination server.
type RegisterRequest struct {
	NodeID      string `json:"node_id"`
	WorkspaceID string `json:"workspace_id"`
	GitBranch   string `json:"git_branch,omitempty"`
	Developer   string `json:"developer"`
	Agent       string `json:"agent"`
	Hostname    string `json:"hostname,omitempty"`
	AuthToken   string `json:"auth_token,omitempty"`
	// Epoch and LastSeq say how far this node has followed the room's change log,
	// so the server can replay whatever was missed. Empty/zero on a first connect.
	Epoch   string `json:"epoch,omitempty"`
	LastSeq uint64 `json:"last_seq,omitempty"`
	// Protocol is the sync protocol version the node speaks (see SyncProtocol).
	Protocol int `json:"protocol,omitempty"`
}

// RegisterResponse confirms registration and returns current workspace snapshot.
type RegisterResponse struct {
	OK          bool          `json:"ok"`
	WorkspaceID string        `json:"workspace_id"`
	NodeID      string        `json:"node_id"`
	ActiveLocks []SymbolLock  `json:"active_locks,omitempty"`
	ActivePeers []ActiveAgent `json:"active_peers,omitempty"`
	Clock       VectorClock   `json:"clock,omitempty"`
	Message     string        `json:"message,omitempty"`
	TotalPeers  int           `json:"total_peers,omitempty"`
	// Epoch identifies this incarnation of the room's in-memory change log.
	Epoch string `json:"epoch,omitempty"`
	// HistoryGap is set when changes the node missed are no longer available for replay.
	HistoryGap bool `json:"history_gap,omitempty"`
	// Activity tells that the server passes on what agents are doing (since 1.6).
	Activity bool `json:"activity,omitempty"`
}

// PatchAck confirms that the server accepted a patch and gave it a place in the room's order.
type PatchAck struct {
	ID  string `json:"id"`
	Seq uint64 `json:"seq"`
}

// SyncReady marks the end of the replay that follows a register_ack.
type SyncReady struct {
	Seq uint64 `json:"seq"`
}

// HeartbeatPayload keeps a daemon session and its locks alive.
type HeartbeatPayload struct {
	NodeID      string   `json:"node_id"`
	WorkspaceID string   `json:"workspace_id"`
	LockIDs     []string `json:"lock_ids,omitempty"`
}

// SymbolLock represents a distributed TTL-backed lock on a file or AST symbol.
type SymbolLock struct {
	ID               string      `json:"id"`
	Key              string      `json:"key"`
	WorkspaceID      string      `json:"workspace_id"`
	FilePath         string      `json:"file_path"`
	SymbolName       string      `json:"symbol_name"`
	OwnerNodeID      string      `json:"owner_node_id"`
	Developer        string      `json:"developer"`
	Agent            string      `json:"agent"`
	Intent           string      `json:"intent"`
	AcquiredAt       time.Time   `json:"acquired_at"`
	ExpiresAt        time.Time   `json:"expires_at"`
	EstimatedSeconds int         `json:"estimated_seconds"`
	Clock            VectorClock `json:"clock,omitempty"`
}

// RemainingSeconds returns the remaining TTL in seconds (minimum 0).
func (l SymbolLock) RemainingSeconds(now time.Time) int {
	rem := int(l.ExpiresAt.Sub(now).Seconds())
	if rem < 0 {
		return 0
	}
	return rem
}

// AcquireLockRequest requests a lock on a file or AST symbol.
type AcquireLockRequest struct {
	FilePath   string `json:"file_path"`
	SymbolName string `json:"symbol_name"`
	Intent     string `json:"intent"`
	Developer  string `json:"developer,omitempty"`
	Agent      string `json:"agent,omitempty"`
	TTLSeconds int    `json:"ttl_seconds,omitempty"`
}

// AcquireLockResponse returns whether the lock was granted or blocked by another agent.
type AcquireLockResponse struct {
	Granted          bool        `json:"granted"`
	Lock             *SymbolLock `json:"lock,omitempty"`
	BlockingLock     *SymbolLock `json:"blocking_lock,omitempty"`
	RemainingSeconds int         `json:"remaining_seconds,omitempty"`
	FreeSymbols      []string    `json:"free_symbols,omitempty"`
	Message          string      `json:"message"`
}

// ReleaseLockRequest releases a previously acquired lock and publishes intent & patch.
type ReleaseLockRequest struct {
	// PatchID is set when the change was already published as a patch_broadcast; the server
	// then only releases the lock.
	PatchID          string        `json:"patch_id,omitempty"`
	FilePath         string        `json:"file_path"`
	SymbolName       string        `json:"symbol_name"`
	Summary          string        `json:"summary"`
	UnifiedDiff      string        `json:"unified_diff,omitempty"`
	Content          string        `json:"content,omitempty"`
	ContentHash      string        `json:"content_hash,omitempty"`
	SymbolPatches    []SymbolPatch `json:"symbol_patches,omitempty"`
	EncryptedPayload string        `json:"encrypted_payload,omitempty"`
}

// ReleaseLockResponse confirms lock release.
type ReleaseLockResponse struct {
	Released bool         `json:"released"`
	Patch    *PatchRecord `json:"patch,omitempty"`
	Message  string       `json:"message"`
}

// ForceUnlockRequest releases all locks owned by the requesting node (or a specific key).
type ForceUnlockRequest struct {
	FilePath   string `json:"file_path,omitempty"`
	SymbolName string `json:"symbol_name,omitempty"`
	AllOwned   bool   `json:"all_owned,omitempty"`
}

// ForceUnlockResponse reports how many locks were released.
type ForceUnlockResponse struct {
	ReleasedCount int    `json:"released_count"`
	Message       string `json:"message"`
}

// LockEvent broadcasts lock acquisition/release/expiration to workspace peers.
type LockEvent struct {
	Action string     `json:"action"` // "acquired", "released", "expired"
	Lock   SymbolLock `json:"lock"`
}

// SymbolPatch carries an AST-level symbol replacement so peers editing DIFFERENT symbols
// in the SAME file can cleanly splice remote edits without overwriting their local work.
type SymbolPatch struct {
	SymbolName string `json:"symbol_name"`
	Kind       string `json:"kind"`
	OldHash    string `json:"old_hash,omitempty"`
	NewHash    string `json:"new_hash"`
	NewSource  string `json:"new_source"`
}

// PatchRecord captures a remote or local change with causal ordering, diff, and AST symbol patches.
// In E2EE mode (default), Content/UnifiedDiff/SymbolPatches are empty on the wire and carried inside
// EncryptedPayload (AES-256-GCM ciphertext), so the central server never sees plaintext source code.
type PatchRecord struct {
	ID               string        `json:"id"`
	Seq              uint64        `json:"seq,omitempty"` // position in the room's total order, assigned by the server
	WorkspaceID      string        `json:"workspace_id"`
	FilePath         string        `json:"file_path"`
	SymbolName       string        `json:"symbol_name,omitempty"`
	OwnerNodeID      string        `json:"owner_node_id"`
	Developer        string        `json:"developer"`
	Agent            string        `json:"agent"`
	Summary          string        `json:"summary"`
	UnifiedDiff      string        `json:"unified_diff,omitempty"`
	Content          string        `json:"content,omitempty"`
	ContentHash      string        `json:"content_hash,omitempty"`
	SymbolPatches    []SymbolPatch `json:"symbol_patches,omitempty"`
	EncryptedPayload string        `json:"encrypted_payload,omitempty"`
	Deleted          bool          `json:"deleted,omitempty"`
	// BaseHash is the hash of the file version this edit started from ("" for a new file).
	BaseHash  string      `json:"base_hash,omitempty"`
	Timestamp time.Time   `json:"timestamp"`
	Clock     VectorClock `json:"clock,omitempty"`

	// Bundle holds the code itself. It is sent only in plaintext code-sync mode; in the
	// default encrypted mode it travels inside EncryptedPayload.
	Bundle *SecretPatchBundle `json:"bundle,omitempty"`

	// Lines counts the changed lines. It is worked out on this machine and never sent.
	Lines *LineCount `json:"-"`
}

// LineCount is the number of lines a change adds and removes.
type LineCount struct{ Added, Removed int }

// WithoutCode returns a copy that carries only metadata.
func (p PatchRecord) WithoutCode() PatchRecord {
	p.UnifiedDiff, p.Content, p.EncryptedPayload = "", "", ""
	p.SymbolPatches, p.Bundle = nil, nil
	return p
}

// ActiveAgent represents a connected developer/agent node in a workspace.
type ActiveAgent struct {
	NodeID      string       `json:"node_id"`
	Developer   string       `json:"developer"`
	Agent       string       `json:"agent"`
	WorkspaceID string       `json:"workspace_id"`
	GitBranch   string       `json:"git_branch,omitempty"`
	Hostname    string       `json:"hostname,omitempty"`
	ConnectedAt time.Time    `json:"connected_at"`
	LastSeen    time.Time    `json:"last_seen"`
	Protocol    int          `json:"protocol,omitempty"` // 0 before AgentSync 1.5
	ActiveLocks []SymbolLock `json:"active_locks,omitempty"`
}

// ShadowConflict describes a remote patch diverted to a shadow buffer due to local unsaved changes.
type ShadowConflict struct {
	FilePath        string    `json:"file_path"`
	SymbolName      string    `json:"symbol_name,omitempty"`
	RemoteDeveloper string    `json:"remote_developer"`
	RemoteAgent     string    `json:"remote_agent"`
	RemoteSummary   string    `json:"remote_summary"`
	RemoteHash      string    `json:"remote_hash"`
	LocalHash       string    `json:"local_hash"`
	ShadowPath      string    `json:"shadow_path"`
	UnifiedDiff     string    `json:"unified_diff,omitempty"`
	DetectedAt      time.Time `json:"detected_at"`
}

// ResolveConflictRequest resolves an active shadow conflict for a file.
// Strategy must be one of: "keep_local", "accept_remote", "mark_merged".
type ResolveConflictRequest struct {
	FilePath string `json:"file_path"`
	Strategy string `json:"strategy"`
}

// ResolveConflictResponse confirms shadow conflict resolution.
type ResolveConflictResponse struct {
	Resolved bool   `json:"resolved"`
	FilePath string `json:"file_path"`
	Strategy string `json:"strategy"`
	Message  string `json:"message"`
}

// PulseResponse returns the real-time state of the workspace for workspace_pulse().
type PulseResponse struct {
	WorkspaceID     string           `json:"workspace_id"`
	GitBranch       string           `json:"git_branch,omitempty"`
	ServerConnected bool             `json:"server_connected"`
	ActiveAgents    []ActiveAgent    `json:"active_agents"`
	TotalAgents     int              `json:"total_agents,omitempty"` // active_agents may be a subset in large rooms
	ActiveLocks     []SymbolLock     `json:"active_locks"`
	RecentChanges   []PatchRecord    `json:"recent_changes"`
	ShadowConflicts []ShadowConflict `json:"shadow_conflicts,omitempty"`
	Clock           VectorClock      `json:"clock,omitempty"`
	OutdatedPeers   []string         `json:"outdated_peers,omitempty"` // who cannot read current changes
	Warning         string           `json:"warning,omitempty"`
}

// PeerContextRequest requests recent peer changes for a specific file.
type PeerContextRequest struct {
	FilePath string `json:"file_path"`
	Limit    int    `json:"limit,omitempty"`
}

// PeerContextResponse returns peer changes, active locks, AST symbols, and shadow conflicts for a file.
type PeerContextResponse struct {
	FilePath        string           `json:"file_path"`
	ActiveLocks     []SymbolLock     `json:"active_locks,omitempty"`
	RecentPatches   []PatchRecord    `json:"recent_patches,omitempty"`
	ShadowConflicts []ShadowConflict `json:"shadow_conflicts,omitempty"`
	Symbols         []string         `json:"symbols,omitempty"`
	FreeSymbols     []string         `json:"free_symbols,omitempty"`
}

// StatusResponse reports local daemon health and connection state for `agentsync status`.
type StatusResponse struct {
	Running         bool             `json:"running"`
	NodeID          string           `json:"node_id"`
	WorkspaceID     string           `json:"workspace_id"`
	WorkspaceRoot   string           `json:"workspace_root"`
	GitBranch       string           `json:"git_branch,omitempty"`
	Developer       string           `json:"developer"`
	Agent           string           `json:"agent"`
	ServerURL       string           `json:"server_url"`
	ServerConnected bool             `json:"server_connected"`
	SocketPath      string           `json:"socket_path"`
	ActiveLocks     []SymbolLock     `json:"active_locks"`
	ActivePeers     []ActiveAgent    `json:"active_peers"`
	ShadowConflicts []ShadowConflict `json:"shadow_conflicts"`
	ASTMergeCount   int64            `json:"ast_merge_count"`
	TotalPeers      int              `json:"total_peers"`
	PendingChanges  int              `json:"pending_changes"`
	LastError       string           `json:"last_error,omitempty"`
	Warning         string           `json:"warning,omitempty"`
	Version         string           `json:"version,omitempty"`
	UptimeSeconds   int64            `json:"uptime_seconds"`
}

// ErrorPayload carries structured error details.
type ErrorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
