package server

import (
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// activityBoard holds the latest activity of each connected machine in a room. The server
// cannot read it. Nothing is broadcast: only machines whose team map is open ask for it, so a
// large room in which nobody looks costs one small message per second and active machine.
type activityBoard struct {
	mu    sync.Mutex
	rev   uint64
	nodes map[string]activityEntry
	left  int // entries without payload

	forgotten uint64 // revision of the newest entry that was dropped
}

type activityEntry struct {
	payload string
	rev     uint64
	at      time.Time
}

// maxTombstones is how many "stopped sharing" notes a room keeps.
const maxTombstones = 256

func (b *activityBoard) set(node, payload string, now time.Time) error {
	if len(payload) > protocol.MaxActivityBytes {
		return errors.New("activity message too large")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	old, known := b.nodes[node]
	wasEmpty := known && old.payload == ""
	if payload == "" && (!known || wasEmpty) {
		return nil
	}
	if b.nodes == nil {
		b.nodes = make(map[string]activityEntry)
	}
	b.rev++
	b.nodes[node] = activityEntry{payload: payload, rev: b.rev, at: now}
	if payload == "" {
		b.left++
	} else if wasEmpty {
		b.left--
	}
	if b.left > maxTombstones {
		b.dropOldTombstones()
	}
	return nil
}

func (b *activityBoard) remove(node string) { _ = b.set(node, "", time.Time{}) }

func (b *activityBoard) dropOldTombstones() {
	var gone []string
	for n, e := range b.nodes {
		if e.payload == "" {
			gone = append(gone, n)
		}
	}
	sort.Slice(gone, func(i, j int) bool { return b.nodes[gone[i]].rev < b.nodes[gone[j]].rev })
	for _, n := range gone[:len(gone)-maxTombstones/2] {
		b.forgotten = b.nodes[n].rev
		b.left--
		delete(b.nodes, n)
	}
}

// since returns what changed after rev, oldest change first, without the caller's own entry.
// If there is more than fits, Revision points to where to continue.
func (b *activityBoard) since(rev uint64, self string, now time.Time) protocol.ActivityResponse {
	b.mu.Lock()
	defer b.mu.Unlock()
	if rev > b.rev {
		rev = 0 // from before a restart of the server
	}
	type change struct {
		node string
		activityEntry
	}
	var changes []change
	for n, e := range b.nodes {
		if e.rev > rev && n != self && (rev > 0 || e.payload != "") {
			changes = append(changes, change{n, e})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].rev < changes[j].rev })
	resp := protocol.ActivityResponse{Revision: b.rev, Forgotten: b.forgotten, Time: now}
	if len(changes) > protocol.MaxActivityNodes {
		changes = changes[:protocol.MaxActivityNodes]
		resp.Revision = changes[len(changes)-1].rev
	}
	for _, c := range changes {
		n := protocol.NodeActivity{NodeID: c.node, Payload: c.payload}
		if c.payload != "" {
			n.AgeMS = max(0, now.Sub(c.at).Milliseconds())
		}
		resp.Nodes = append(resp.Nodes, n)
	}
	return resp
}
