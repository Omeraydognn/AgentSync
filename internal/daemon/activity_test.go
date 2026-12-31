package daemon_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func (n *node) share(on bool) (r protocol.ActivityShareResponse) {
	n.call(protocol.MsgActivityShare, protocol.ActivityShareRequest{On: on}, &r)
	return r
}

func (n *node) report(r protocol.ActivityReport) {
	if r.Session == "" {
		r.Session = "s1"
	}
	if r.State == "" {
		r.State = protocol.AgentWorking
	}
	if r.At.IsZero() {
		r.At = time.Now()
	}
	n.call(protocol.MsgActivityReport, r, new(any))
}

func (n *node) team() (v protocol.TeamView) {
	n.call(protocol.MsgTeamReq, nil, &v)
	return v
}

// other returns the member that is not this machine.
func (n *node) other() protocol.TeamMember {
	for _, m := range n.team().Members {
		if !m.Self {
			return m
		}
	}
	return protocol.TeamMember{}
}

func TestTeammatesSeeWhatAnAgentDoes(t *testing.T) {
	addr := freeAddr(t)
	stopServer := startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"p.go": twoFuncs, ".env": "x"})
	path := func(name string) string { return filepath.Join(a.dir, name) }

	a.report(protocol.ActivityReport{Action: protocol.ActionRead, Path: path("p.go")})
	if v := a.team(); v.Sharing || !v.ServerSupports || len(v.Members[0].Agents) != 0 {
		t.Fatalf("activity must be off until it is switched on: %+v", v)
	}
	if r := a.share(true); !r.On {
		t.Fatalf("not switched on: %+v", r)
	}
	a.report(protocol.ActivityReport{Action: protocol.ActionRead, Path: path("p.go")})
	a.report(protocol.ActivityReport{Action: protocol.ActionWrite, Path: path("p.go"), Added: 2, Removed: 1})
	a.report(protocol.ActivityReport{Action: protocol.ActionWrite, Path: path("p.go"), Added: 3})
	a.report(protocol.ActivityReport{Action: protocol.ActionRead, Path: path(".env")})
	a.report(protocol.ActivityReport{Action: protocol.ActionRun})
	a.report(protocol.ActivityReport{Action: protocol.ActionRead, Path: filepath.Join(filepath.Dir(a.dir), "outside.txt")})

	var agent protocol.AgentActivity
	eventually(t, 10*time.Second, "b to see a's agent", func() bool {
		if o := b.other(); o.Shares && len(o.Agents) == 1 && len(o.Agents[0].Events) == 5 {
			agent = o.Agents[0]
			return true
		}
		return false
	})
	want := []protocol.ActivityEvent{
		{Action: "read", File: "p.go"},
		{Action: "write", File: "p.go", Added: 5, Removed: 1},
		{Action: "read"}, // .env: that something was read, but not what
		{Action: "run"},
		{Action: "read"}, // outside the project
	}
	for i, e := range agent.Events {
		if e.AgeMS < 0 || e.AgeMS > 10_000 {
			t.Errorf("event %d is %d ms old", i, e.AgeMS)
		}
		e.AgeMS = 0
		if e != want[i] {
			t.Errorf("event %d: got %+v, want %+v", i, e, want[i])
		}
	}
	if agent.State != protocol.AgentWorking {
		t.Errorf("state %q", agent.State)
	}
	if o := a.other(); o.Shares {
		t.Error("b does not share anything and must not look idle")
	}

	// A new connection sends the current state again.
	stopServer()
	eventually(t, 10*time.Second, "disconnect", func() bool { return !b.status().ServerConnected && !a.status().ServerConnected })
	if o := b.other(); o.Shares {
		t.Error("activity is shown although nobody can know it any more")
	}
	startServer(t, addr)
	eventually(t, 30*time.Second, "activity after a server restart", func() bool { return len(b.other().Agents) == 1 })

	a.share(false)
	eventually(t, 10*time.Second, "activity to disappear", func() bool { o := b.other(); return o.NodeID != "" && !o.Shares })
}

func TestAgentStateSurvivesReportsInTheWrongOrder(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	n := startNode(t, addr, t.TempDir(), false)
	n.waitConnected()
	n.share(true)
	state := func() string {
		if as := n.team().Members[0].Agents; len(as) == 1 {
			return as[0].State
		}
		return "none"
	}
	t0 := time.Now().Add(-time.Minute)
	n.report(protocol.ActivityReport{At: t0})
	n.report(protocol.ActivityReport{State: protocol.AgentWaiting, At: t0.Add(10 * time.Second)})
	n.report(protocol.ActivityReport{Action: protocol.ActionRun, At: t0.Add(9 * time.Second)})
	if s := state(); s != protocol.AgentWaiting {
		t.Errorf("an overtaken report woke the agent up: %s", s)
	}
	n.report(protocol.ActivityReport{At: t0.Add(20 * time.Second)})
	if s := state(); s != protocol.AgentWorking {
		t.Errorf("a new prompt: %s", s)
	}
	n.report(protocol.ActivityReport{State: protocol.AgentEnded, At: t0.Add(30 * time.Second)})
	n.report(protocol.ActivityReport{Action: protocol.ActionRun, At: t0.Add(29 * time.Second)})
	if s := state(); s != protocol.AgentEnded {
		t.Errorf("the session is over: %s", s)
	}
}

func TestStopWinsOverAToolReportThatOvertookIt(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	n := startNode(t, addr, t.TempDir(), false)
	n.waitConnected()
	n.share(true)
	t0 := time.Now().Add(-time.Minute)
	n.report(protocol.ActivityReport{Action: protocol.ActionRun, At: t0.Add(5 * time.Millisecond)})
	n.report(protocol.ActivityReport{Session: "helper", Parent: "s1", Action: protocol.ActionRun, At: t0})
	n.report(protocol.ActivityReport{Session: "orphan", Parent: "unseen", Action: protocol.ActionRun, At: t0})
	n.report(protocol.ActivityReport{State: protocol.AgentEnded, At: t0})
	n.report(protocol.ActivityReport{Session: "unseen", State: protocol.AgentEnded, At: t0})
	for _, a := range n.team().Members[0].Agents {
		if a.State != protocol.AgentEnded {
			t.Errorf("%s is still %s", a.ID, a.State)
		}
	}
}

func TestIgnoredFilesAndLinksOutOfTheProjectHaveNoName(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	secret := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(secret, []byte("x"), 0o600)
	n := startNode(t, addr, dir, false)
	n.write(".gitignore", "private/\n")
	n.write("private/plan.txt", "x")
	n.write("ok.txt", "x")
	links := os.Symlink(secret, filepath.Join(dir, "link.txt")) == nil // needs a privilege on Windows
	n.waitConnected()
	n.share(true)
	for i, tt := range []struct{ path, want string }{
		{"ok.txt", "ok.txt"}, {"private/plan.txt", ""}, {"gone.txt", "gone.txt"}, {".", ""}, {".ssh", ""}, {"link.txt", ""},
	} {
		if tt.path == "link.txt" && !links {
			continue
		}
		s := string(rune('a' + i))
		n.report(protocol.ActivityReport{Session: s, Action: protocol.ActionRead, Path: filepath.Join(dir, tt.path)})
		for _, a := range n.team().Members[0].Agents {
			if a.ID == s && a.Events[0].File != tt.want {
				t.Errorf("%s: shown as %q, want %q", tt.path, a.Events[0].File, tt.want)
			}
		}
	}
}

func TestTeamViewShowsChangesLocksAndLineCounts(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"p.go": twoFuncs})
	a.write("new.txt", "1\n2\n3\n")
	var lock protocol.AcquireLockResponse
	a.call(protocol.MsgAcquireLock, protocol.AcquireLockRequest{FilePath: "p.go", SymbolName: "A", Intent: "faster A"}, &lock)
	for _, n := range []*node{a, b} {
		eventually(t, 10*time.Second, "the change and the lock", func() bool {
			v := n.team()
			locked := false
			for _, m := range v.Members {
				locked = locked || (len(m.Locks) == 1 && m.Locks[0].Intent == "faster A" && m.Self == (n == a))
			}
			return locked && len(v.Changes) == 1 && v.Changes[0].File == "new.txt" && v.Changes[0].Counted &&
				v.Changes[0].Added == 3 && v.Changes[0].Removed == 0 && !v.Changes[0].Deleted
		})
	}
}
