package protocol

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Activity is what an AI agent is doing right now: which file it reads or changes. It is
// shared only if the user turned that on, always encrypted, and never stored: the server keeps
// just the latest state of each connected machine in memory.

// What an agent can do, as far as teammates are told. Commands, search terms, web addresses,
// prompts and code never leave the machine.
const (
	ActionRead     = "read"
	ActionWrite    = "write"
	ActionSearch   = "search"
	ActionRun      = "run"
	ActionWeb      = "web"
	ActionDelegate = "delegate"
	ActionOther    = "other"
)

// States of an agent session.
const (
	AgentWorking = "working" // has a task and has not finished it
	AgentWaiting = "waiting" // finished; it is the human's turn
	AgentEnded   = "ended"   // the session is over
)

const (
	// MaxActivityBytes is the largest encrypted activity message.
	MaxActivityBytes = 4 << 10
	// MaxActivityNodes is how many machines one activity response covers.
	MaxActivityNodes = 100

	maxActivityAgents = 8
	maxActivityEvents = 8
	maxActivityLines  = 1_000_000
)

// ActivityReport is what `agentsync hook` tells the local daemon.
type ActivityReport struct {
	Tool    string    `json:"tool"`             // which AI agent, e.g. "claude"
	Session string    `json:"session"`          // opaque
	Parent  string    `json:"parent,omitempty"` // the session that started this one
	State   string    `json:"state"`            // AgentWorking, AgentWaiting or AgentEnded
	Action  string    `json:"action,omitempty"` // empty if only the state changed
	Path    string    `json:"path,omitempty"`   // absolute
	Added   int       `json:"added,omitempty"`
	Removed int       `json:"removed,omitempty"`
	At      time.Time `json:"at"`
}

// ActivityEvent is one thing an agent did.
type ActivityEvent struct {
	Action  string `json:"a"`
	File    string `json:"f,omitempty"` // relative to the project; empty if it is not shared
	Added   int    `json:"p,omitempty"`
	Removed int    `json:"m,omitempty"`
	AgeMS   int64  `json:"t"` // milliseconds before the snapshot was taken
}

// AgentActivity is one agent session on one machine.
type AgentActivity struct {
	ID     string          `json:"id"`
	Tool   string          `json:"tool"`
	State  string          `json:"state"`
	AgeMS  int64           `json:"t"` // since it was last heard of
	Events []ActivityEvent `json:"events,omitempty"`
}

// ActivitySnapshot is everything the agents of one machine did lately. Ages are used instead
// of times because clocks of different machines disagree.
type ActivitySnapshot struct {
	Developer string          `json:"dev"`
	Run       string          `json:"run"` // identifies one run of the daemon
	Seq       uint64          `json:"seq"` // grows with every snapshot of that run
	Agents    []AgentActivity `json:"agents"`
}

// ActivityUpdate replaces the sender's activity on the server. An empty payload removes it.
type ActivityUpdate struct {
	Payload string `json:"payload"`
}

// ActivityRequest asks for activity that changed after revision Since (0 = everything).
type ActivityRequest struct {
	Since uint64 `json:"since"`
}

// NodeActivity is the encrypted activity of one machine.
type NodeActivity struct {
	NodeID  string `json:"node_id"`
	Payload string `json:"payload"` // empty: it no longer shares any
	AgeMS   int64  `json:"age_ms"`  // since the server received it
}

// ActivityResponse answers an ActivityRequest. Ask again with Since = Revision.
type ActivityResponse struct {
	Revision uint64         `json:"revision"`
	Nodes    []NodeActivity `json:"nodes,omitempty"`
	// Forgotten is the latest revision at which a machine left that the server no longer lists.
	// Who has not read that far has to start again from 0.
	Forgotten uint64    `json:"forgotten,omitempty"`
	Time      time.Time `json:"time"` // the server's clock
}

// ActivityShareRequest turns sharing on or off in the running daemon.
type ActivityShareRequest struct {
	On bool `json:"on"`
}

// ActivityShareResponse says whether activity is shared, and why not if it cannot be.
type ActivityShareResponse struct {
	On     bool   `json:"on"`
	Reason string `json:"reason,omitempty"`
}

// TeamMember is one machine in the room, as shown on the team map.
type TeamMember struct {
	NodeID    string          `json:"node_id"`
	Developer string          `json:"developer"`
	Agent     string          `json:"agent"`
	Self      bool            `json:"self,omitempty"`
	Shares    bool            `json:"shares"` // false: nothing is known about what its agents do
	Agents    []AgentActivity `json:"agents,omitempty"`
	Locks     []TeamLock      `json:"locks,omitempty"`
}

// TeamLock is a lock as shown on the team map.
type TeamLock struct {
	File        string `json:"file"`
	Symbol      string `json:"symbol"`
	Agent       string `json:"agent"`
	Intent      string `json:"intent"`
	SecondsLeft int    `json:"seconds_left"`
}

// TeamChange is a change that was synced to the team.
type TeamChange struct {
	ID        string `json:"id"`
	NodeID    string `json:"node_id"`
	Developer string `json:"developer"`
	File      string `json:"file"`
	Summary   string `json:"summary,omitempty"`
	Added     int    `json:"added"`
	Removed   int    `json:"removed"`
	Counted   bool   `json:"counted"` // false: the number of lines is not known
	Deleted   bool   `json:"deleted,omitempty"`
	AgeMS     int64  `json:"age_ms"`
}

// TeamConflict is a file on this machine that needs a decision.
type TeamConflict struct {
	File      string `json:"file"`
	Developer string `json:"developer"`
}

// TeamView is everything the team map shows.
type TeamView struct {
	NoKey           bool           `json:"no_key,omitempty"` // activity is neither sent nor read, see daemon.ActivityBlocker
	GitBranch       string         `json:"git_branch,omitempty"`
	ServerConnected bool           `json:"server_connected"`
	ServerSupports  bool           `json:"server_supports"` // the server passes activity on
	Sharing         bool           `json:"sharing"`         // this machine shares its activity
	Warning         string         `json:"warning,omitempty"`
	TotalMembers    int            `json:"total_members"`
	Members         []TeamMember   `json:"members"`
	Changes         []TeamChange   `json:"changes"`
	Conflicts       []TeamConflict `json:"conflicts"`
}

// activityKey keeps activity messages and code apart cryptographically.
func activityKey(key []byte) []byte {
	sum := sha256.Sum256(append([]byte("agentsync-activity-key-v1:"), key...))
	return sum[:]
}

func activityAAD(room, nodeID string) []byte {
	b, _ := json.Marshal([]string{"agentsync-activity-v1", room, nodeID})
	return b
}

// EncryptActivity encrypts a snapshot for a room, dropping the oldest events until the result
// is small enough.
func EncryptActivity(key []byte, room, nodeID string, snap ActivitySnapshot) (string, error) {
	gcm, err := newGCM(activityKey(key))
	if err != nil {
		return "", err
	}
	snap.Agents = append([]AgentActivity(nil), snap.Agents[:min(len(snap.Agents), maxActivityAgents)]...)
	for keep := maxActivityEvents; keep >= 0; keep-- {
		for i := range snap.Agents {
			ev := snap.Agents[i].Events
			snap.Agents[i].Events = ev[max(0, len(ev)-keep):]
		}
		plain, err := json.Marshal(snap)
		if err != nil {
			return "", err
		}
		nonce := make([]byte, gcm.NonceSize())
		if _, err := rand.Read(nonce); err != nil {
			return "", err
		}
		out := base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, plain, activityAAD(room, nodeID)))
		if len(out) <= MaxActivityBytes {
			return out, nil
		}
	}
	return "", fmt.Errorf("activity does not fit into %d bytes", MaxActivityBytes)
}

// DecryptActivity reverses EncryptActivity and removes everything a teammate has no business
// sending, such as unknown actions or paths that lead out of the project.
func DecryptActivity(key []byte, room, nodeID, payload string) (ActivitySnapshot, error) {
	var snap ActivitySnapshot
	if len(payload) > MaxActivityBytes {
		return snap, fmt.Errorf("activity message too large")
	}
	gcm, err := newGCM(activityKey(key))
	if err != nil {
		return snap, err
	}
	data, err := base64.StdEncoding.DecodeString(payload)
	if err != nil || len(data) < gcm.NonceSize() {
		return snap, fmt.Errorf("malformed activity message")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], activityAAD(room, nodeID))
	if err != nil {
		return snap, fmt.Errorf("decrypt activity: %w", err)
	}
	if err := json.NewDecoder(bytes.NewReader(plain)).Decode(&snap); err != nil {
		return ActivitySnapshot{}, err
	}
	snap.Developer = shorten(snap.Developer, 128)
	snap.Agents = snap.Agents[:min(len(snap.Agents), maxActivityAgents)]
	for i := range snap.Agents {
		a := &snap.Agents[i]
		a.ID, a.Tool = shorten(a.ID, 32), shorten(a.Tool, 32)
		if a.State != AgentWorking && a.State != AgentEnded {
			a.State = AgentWaiting
		}
		a.AgeMS = max(0, a.AgeMS)
		a.Events = a.Events[max(0, len(a.Events)-maxActivityEvents):]
		for j := range a.Events {
			e := &a.Events[j]
			if !KnownAction(e.Action) {
				e.Action = ActionOther
			}
			e.File, _ = SafeRelativePath(e.File) // empty if it is not acceptable
			e.Added = min(max(0, e.Added), maxActivityLines)
			e.Removed = min(max(0, e.Removed), maxActivityLines)
			e.AgeMS = max(0, e.AgeMS)
		}
	}
	return snap, nil
}

// KnownAction reports whether a is one of the Action constants.
func KnownAction(a string) bool {
	switch a {
	case ActionRead, ActionWrite, ActionSearch, ActionRun, ActionWeb, ActionDelegate, ActionOther:
		return true
	}
	return false
}

func shorten(s string, n int) string {
	if len(s) > n {
		s = s[:n]
	}
	return strings.ToValidUTF8(s, "")
}
