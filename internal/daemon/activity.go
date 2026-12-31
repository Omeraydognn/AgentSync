package daemon

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/merge"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	// activityInterval is the shortest time between two activity messages.
	activityInterval = time.Second
	// forgetAgentAfter removes sessions that ended without saying so, such as a crash.
	forgetAgentAfter = 30 * time.Minute
	// What a finished session did stays visible for a while.
	forgetEndedAfter = 10 * time.Minute
	// A tool can finish reporting just after the agent said it is done.
	lateReport     = 2 * time.Second
	maxAgents      = 8
	maxAgentEvents = 8
	maxTeamChanges = 30
	// maxActivityPages bounds one fetch: a busy large room never runs out of news.
	maxActivityPages = 15
)

// activityTracker knows what the agents on this machine are doing, and what teammates said
// about theirs. Nothing of it is written to disk.
type activityTracker struct {
	mu     sync.Mutex
	run    string
	seq    uint64
	on     bool
	agents map[string]*trackedAgent
	dirty  bool // there is something teammates do not know yet

	room      string
	supported bool
	since     uint64
	forgotten uint64 // see protocol.ActivityResponse
	peers     map[string]peerActivity
	clockSkew time.Duration // how far the server's clock is ahead of ours

	fetchMu sync.Mutex // one fetch at a time, however many maps are open
	fetched time.Time
}

type trackedAgent struct {
	tool    string
	parent  string
	state   string
	stateAt time.Time
	told    bool // the agent itself said so; otherwise it follows from an action
	seen    time.Time
	events  []trackedEvent
}

type trackedEvent struct {
	protocol.ActivityEvent
	at time.Time
}

type peerActivity struct {
	snap protocol.ActivitySnapshot
	at   time.Time // when the snapshot was taken, by this machine's clock
}

// joined is called whenever the daemon has entered a room.
func (t *activityTracker) joined(room string, supported bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.room != "" && t.room != room {
		t.agents = nil // that was on another branch
	}
	t.room, t.supported = room, supported
	t.since, t.forgotten, t.peers, t.dirty = 0, 0, nil, t.on
}

// ActivityBlocker says why a project cannot share activity, or "".
func ActivityBlocker(serverURL, inviteCode, passphrase string) string {
	switch {
	case serverURL == "":
		return "this project has no server"
	case strings.TrimSpace(inviteCode) == "" && strings.TrimSpace(passphrase) == "":
		// A key derived from the git remote can be guessed by others.
		return "it needs an invite code or a team passphrase, so that only your team can read it"
	}
	return ""
}

func (d *Daemon) activityBlocker() string {
	if reason := ActivityBlocker(d.cfg.ServerURL, d.cfg.InviteCode, d.cfg.E2EEKey); reason != "" {
		return reason
	}
	if len(d.e2eeKey) != 32 {
		return "encryption is switched off"
	}
	return ""
}

// setActivitySharing switches sharing on or off and returns why it could not be switched on.
func (d *Daemon) setActivitySharing(on bool) (reason string) {
	if on {
		if reason = d.activityBlocker(); reason != "" {
			d.logger.Printf("[daemon] activity is not shared: %s", reason)
			on = false
		}
	}
	t := &d.activity
	t.mu.Lock()
	if t.on != on {
		t.on, t.agents, t.dirty = on, nil, true
	}
	t.mu.Unlock()
	return reason
}

// recordActivity takes note of what an agent on this machine did.
func (d *Daemon) recordActivity(r protocol.ActivityReport) {
	t := &d.activity
	t.mu.Lock()
	on := t.on
	t.mu.Unlock()
	if !on || r.Session == "" || len(r.Session) > 32 || (r.Action != "" && !protocol.KnownAction(r.Action)) {
		return
	}
	now := time.Now()
	if r.At.IsZero() || r.At.After(now) {
		r.At = now
	}
	file := d.shareablePath(r.Path)

	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.on {
		return
	}
	if r.State == protocol.AgentEnded { // its helpers do not outlive it
		for _, h := range t.agents {
			if h.parent == r.Session {
				h.state, h.stateAt, h.told = protocol.AgentEnded, r.At, true
				t.dirty = true
			}
		}
		if t.agents[r.Session] == nil {
			return
		}
	}
	a := t.agents[r.Session]
	if a == nil {
		if t.agents == nil {
			t.agents = make(map[string]*trackedAgent)
		}
		a = &trackedAgent{tool: r.Tool, parent: r.Parent}
		t.agents[r.Session] = a
	}
	// Reports come from separate processes and can overtake each other.
	since := r.At.Sub(a.stateAt)
	told := r.Action == ""
	if (since > 0 && (told || a.state == protocol.AgentWorking || since > lateReport)) || (told && !a.told && since > -lateReport) {
		a.state, a.stateAt, a.told = r.State, r.At, told
	}
	if r.At.After(a.seen) {
		a.seen = r.At
	}
	if r.Action != "" {
		a.add(trackedEvent{protocol.ActivityEvent{Action: r.Action, File: file, Added: max(0, r.Added), Removed: max(0, r.Removed)}, r.At})
	}
	t.dirty = true
}

func (a *trackedAgent) add(e trackedEvent) {
	if n := len(a.events); n > 0 {
		if last := &a.events[n-1]; last.Action == e.Action && last.File == e.File {
			last.Added += e.Added
			last.Removed += e.Removed
			if e.at.After(last.at) {
				last.at = e.at
			}
			return
		}
	}
	a.events = append(a.events, e)
	sort.SliceStable(a.events, func(i, j int) bool { return a.events[i].at.Before(a.events[j].at) })
	a.events = a.events[max(0, len(a.events)-maxAgentEvents):]
}

// shareablePath turns an absolute path into the name teammates may see. It is empty for
// directories, for files outside the project, and for every file that is not synced either.
func (d *Daemon) shareablePath(path string) string {
	if path == "" || !filepath.IsAbs(path) {
		return ""
	}
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		return ""
	}
	// Resolve links on both sides: a link can lead out of the project, and the project itself
	// may have been opened through one.
	real, err := filepath.EvalSymlinks(path)
	missing := err != nil
	if missing {
		dir, err := filepath.EvalSymlinks(filepath.Dir(path)) // the file may be gone by now
		if err != nil {
			return ""
		}
		real = filepath.Join(dir, filepath.Base(path))
	}
	root, err := filepath.EvalSymlinks(d.cfg.WorkspaceRoot)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(root, real)
	if err != nil {
		return ""
	}
	norm, err := protocol.SafeRelativePath(filepath.ToSlash(rel))
	if err != nil || neverSync(norm) || (missing && neverSync(norm+"/x")) { // may be meant as a directory
		return ""
	}
	if d.repo() == nil {
		if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
			return "" // git does not work, so nobody can tell which files are ignored
		}
	} else if d.repo().ignored([]string{norm})[norm] {
		return ""
	}
	return norm
}

// snapshot returns the agents of this machine. The caller holds t.mu.
func (t *activityTracker) snapshot(now time.Time) []protocol.AgentActivity {
	out := make([]protocol.AgentActivity, 0, len(t.agents))
	for id, a := range t.agents {
		v := protocol.AgentActivity{ID: id, Tool: a.tool, State: a.state, AgeMS: now.Sub(a.seen).Milliseconds()}
		for _, e := range a.events {
			e.AgeMS = now.Sub(e.at).Milliseconds()
			v.Events = append(v.Events, e.ActivityEvent)
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AgeMS != out[j].AgeMS {
			return out[i].AgeMS < out[j].AgeMS
		}
		return out[i].ID < out[j].ID
	})
	return out[:min(len(out), maxAgents)]
}

func (d *Daemon) activityLoop(ctx context.Context) {
	tick := time.NewTicker(activityInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			d.sendActivity(time.Now())
		}
	}
}

// sendActivity tells the room about this machine's agents if there is something new.
func (d *Daemon) sendActivity(now time.Time) {
	d.mu.RLock()
	conn, room, ready := d.wsConn, d.wsRoom, d.ready
	d.mu.RUnlock()

	t := &d.activity
	t.mu.Lock()
	for id, a := range t.agents {
		if quiet := now.Sub(a.seen); quiet > forgetAgentAfter || (a.state == protocol.AgentEnded && quiet > forgetEndedAfter) {
			delete(t.agents, id)
			t.dirty = true
		}
	}
	if !t.dirty || !ready || conn == nil || !t.supported || t.room != room {
		t.mu.Unlock()
		return
	}
	t.dirty = false
	t.seq++
	on := t.on
	snap := protocol.ActivitySnapshot{Developer: d.cfg.Developer, Run: t.run, Seq: t.seq, Agents: t.snapshot(now)}
	t.mu.Unlock()

	var up protocol.ActivityUpdate
	if on {
		var err error
		if up.Payload, err = protocol.EncryptActivity(d.e2eeKey, room, d.nodeID, snap); err != nil {
			d.logger.Printf("[daemon] cannot share activity: %v", err)
			return
		}
	}
	_ = d.sendOn(conn, protocol.MsgActivity, "", up) // a new connection sends it again
}

// fetchActivity asks the server for news about teammates' agents.
func (d *Daemon) fetchActivity(ctx context.Context) {
	t := &d.activity
	t.fetchMu.Lock()
	defer t.fetchMu.Unlock()
	if time.Since(t.fetched) < activityInterval/2 || d.activityBlocker() != "" {
		return
	}
	for range maxActivityPages {
		t.mu.Lock()
		since, room, supported := t.since, t.room, t.supported
		t.mu.Unlock()
		var resp protocol.ActivityResponse
		if !supported || !d.isServerConnected() ||
			d.callServer(ctx, protocol.MsgActivityReq, protocol.ActivityRequest{Since: since}, &resp) != nil {
			return
		}
		t.fetched = time.Now()
		again := false
		t.mu.Lock()
		if t.room == room && t.since == since { // else: reconnected in the meantime
			t.clockSkew = time.Until(resp.Time)
			if again = since > 0 && resp.Forgotten > max(since, t.forgotten); again {
				t.since, t.peers = 0, nil // somebody left unnoticed
			} else {
				t.since = resp.Revision
				d.takePeerActivity(room, resp.Nodes)
			}
			t.forgotten = max(t.forgotten, resp.Forgotten)
		}
		t.mu.Unlock()
		if !again && len(resp.Nodes) < protocol.MaxActivityNodes {
			return
		}
	}
}

// takePeerActivity stores what the server passed on. The caller holds d.activity.mu.
func (d *Daemon) takePeerActivity(room string, nodes []protocol.NodeActivity) {
	t := &d.activity
	if t.peers == nil {
		t.peers = make(map[string]peerActivity)
	}
	for _, n := range nodes {
		if n.Payload == "" {
			delete(t.peers, n.NodeID)
			continue
		}
		snap, err := protocol.DecryptActivity(d.e2eeKey, room, n.NodeID, n.Payload)
		if err != nil {
			delete(t.peers, n.NodeID)
			continue
		}
		if old, ok := t.peers[n.NodeID]; ok && old.snap.Run == snap.Run && snap.Seq <= old.snap.Seq {
			continue // the server repeats an old message
		}
		t.peers[n.NodeID] = peerActivity{snap: snap, at: time.Now().Add(-time.Duration(max(0, n.AgeMS)) * time.Millisecond)}
	}
}

// agentsAt returns the agents of a teammate with ages as of now.
func (p peerActivity) agentsAt(now time.Time) []protocol.AgentActivity {
	passed := max(0, now.Sub(p.at).Milliseconds())
	out := make([]protocol.AgentActivity, 0, len(p.snap.Agents))
	for _, a := range p.snap.Agents {
		a.AgeMS += passed
		if a.AgeMS > forgetAgentAfter.Milliseconds() || (a.State == protocol.AgentEnded && a.AgeMS > forgetEndedAfter.Milliseconds()) {
			continue
		}
		events := make([]protocol.ActivityEvent, len(a.Events))
		for i, e := range a.Events {
			e.AgeMS += passed
			events[i] = e
		}
		a.Events = events
		out = append(out, a)
	}
	return out
}

// teamView collects what the team map shows. Everything in it was observed: a member that
// does not share its activity is marked as such instead of being shown as idle.
func (d *Daemon) teamView(ctx context.Context) protocol.TeamView {
	d.fetchActivity(ctx)
	pulse := d.pulse(ctx)
	now := time.Now()

	view := protocol.TeamView{
		GitBranch:       pulse.GitBranch,
		ServerConnected: d.isServerConnected(),
		NoKey:           d.activityBlocker() != "",
		Warning:         pulse.Warning,
		Members:         []protocol.TeamMember{},
		Changes:         []protocol.TeamChange{},
		Conflicts:       []protocol.TeamConflict{},
	}
	members := map[string]*protocol.TeamMember{
		d.nodeID: {NodeID: d.nodeID, Developer: d.cfg.Developer, Agent: d.cfg.Agent, Self: true},
	}
	for _, p := range pulse.ActiveAgents {
		if p.NodeID != d.nodeID {
			members[p.NodeID] = &protocol.TeamMember{NodeID: p.NodeID, Developer: p.Developer, Agent: p.Agent}
		}
	}

	t := &d.activity
	t.mu.Lock()
	view.ServerSupports, view.Sharing = t.supported, t.on
	serverNow := now
	if view.ServerConnected && t.supported {
		serverNow = now.Add(t.clockSkew)
	}
	if t.on {
		members[d.nodeID].Shares, members[d.nodeID].Agents = true, t.snapshot(now)
	}
	if view.ServerConnected { // otherwise it would only be getting older
		for id, p := range t.peers {
			m := members[id]
			if m == nil { // the server lists only some members of a large room
				m = &protocol.TeamMember{NodeID: id, Developer: p.snap.Developer}
				members[id] = m
			}
			m.Shares, m.Agents = true, p.agentsAt(now)
		}
	}
	t.mu.Unlock()

	for _, l := range pulse.ActiveLocks {
		if !view.ServerConnected && !l.ExpiresAt.After(now) {
			continue
		}
		m := members[l.OwnerNodeID]
		if m == nil {
			m = &protocol.TeamMember{NodeID: l.OwnerNodeID, Developer: l.Developer, Agent: l.Agent}
			members[l.OwnerNodeID] = m
		}
		m.Locks = append(m.Locks, protocol.TeamLock{
			File: l.FilePath, Symbol: l.SymbolName, Agent: l.Agent, Intent: l.Intent, SecondsLeft: l.RemainingSeconds(serverNow),
		})
	}
	for _, m := range members {
		view.Members = append(view.Members, *m)
	}
	sort.Slice(view.Members, func(i, j int) bool {
		a, b := view.Members[i], view.Members[j]
		if a.Self != b.Self {
			return a.Self
		}
		if a.Developer != b.Developer {
			return a.Developer < b.Developer
		}
		return a.NodeID < b.NodeID
	})
	view.TotalMembers = max(pulse.TotalAgents, len(view.Members))

	view.Changes = d.teamChanges(pulse.RecentChanges, now, serverNow)
	for _, c := range pulse.ShadowConflicts {
		view.Conflicts = append(view.Conflicts, protocol.TeamConflict{File: c.FilePath, Developer: c.RemoteDeveloper})
	}
	return view
}

// teamChanges lists the latest changes, newest first. The server knows who changed which file;
// only this machine, which can decrypt the change, knows how many lines.
func (d *Daemon) teamChanges(recent []protocol.PatchRecord, now, serverNow time.Time) []protocol.TeamChange {
	byID := make(map[string]protocol.PatchRecord)
	for _, p := range recent {
		byID[p.ID] = p
	}
	ownClock := make(map[string]bool)
	d.mu.RLock()
	for _, p := range d.recentPatches {
		byID[p.ID] = p
		ownClock[p.ID] = p.OwnerNodeID == d.nodeID
	}
	d.mu.RUnlock()

	out := make([]protocol.TeamChange, 0, len(byID))
	for id, p := range byID {
		at := serverNow
		if ownClock[id] {
			at = now
		}
		c := protocol.TeamChange{
			ID: p.ID, NodeID: p.OwnerNodeID, Developer: p.Developer, File: p.FilePath, Summary: p.Summary,
			Deleted: p.ContentHash == "", AgeMS: max(0, at.Sub(p.Timestamp).Milliseconds()),
		}
		if p.Lines != nil {
			c.Added, c.Removed, c.Counted = p.Lines.Added, p.Lines.Removed, true
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].AgeMS != out[j].AgeMS {
			return out[i].AgeMS < out[j].AgeMS
		}
		return out[i].ID < out[j].ID
	})
	return out[:min(len(out), maxTeamChanges)]
}

// countLines counts the lines a change adds and removes. It returns nil if that is not known,
// as for binary files and deletions.
func countLines(b *protocol.SecretPatchBundle, baseHash string) *protocol.LineCount {
	if b == nil || b.Deleted || len(b.Binary) > 0 || (b.Base == nil && baseHash != "") {
		return nil
	}
	var base string
	if b.Base != nil {
		base = *b.Base
	}
	added, removed, ok := merge.CountLines([]byte(base), []byte(b.Content))
	if !ok {
		return nil
	}
	return &protocol.LineCount{Added: added, Removed: removed}
}
