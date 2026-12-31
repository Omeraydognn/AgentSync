package daemon_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func remove(t *testing.T, n *node, name string) {
	t.Helper()
	if err := os.Remove(filepath.Join(n.dir, name)); err != nil {
		t.Fatal(err)
	}
}

func TestEditsMadeWhileTheDaemonIsStoppedAreSent(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "one\n", "gone.txt": "x\n", "same.txt": "s\n"})
	a.write("n.txt", "two\n")
	eventually(t, 5*time.Second, "edit", func() bool { return b.read("n.txt") == "two\n" })
	a.stop()

	a.write("n.txt", "three\n")
	a.write("new/file.txt", "new\n")
	remove(t, a, "gone.txt")
	a = room(t, addr, a.dir)
	eventually(t, 5*time.Second, "edits made while stopped", func() bool {
		return b.read("n.txt") == "three\n" && b.read("new/file.txt") == "new\n" && b.read("gone.txt") == ""
	})
	if b.read("same.txt") != "s\n" || len(a.status().ShadowConflicts)+len(b.status().ShadowConflicts) != 0 {
		t.Fatal("something else changed")
	}
}

// Both sides edit the file while one of them is stopped. Both changes must survive.
func TestEditsOnBothSidesOfARestartAreMerged(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "1\n2\n3\n4\n5\n6\n7\n"})
	a.write("n.txt", "1\n2\n3\n4\n5\n6\n7\n8\n")
	eventually(t, 5*time.Second, "edit", func() bool { return strings.HasSuffix(b.read("n.txt"), "8\n") })
	a.stop()

	b.write("n.txt", "ONE\n2\n3\n4\n5\n6\n7\n8\n")
	time.Sleep(500 * time.Millisecond)
	a.write("n.txt", "1\n2\n3\n4\n5\n6\n7\nEIGHT\n")
	a = room(t, addr, a.dir)
	want := "ONE\n2\n3\n4\n5\n6\n7\nEIGHT\n"
	eventually(t, 6*time.Second, "merge on both sides", func() bool { return a.read("n.txt") == want && b.read("n.txt") == want })
}

// The change could not be delivered before the daemon stopped.
func TestEditsMadeOfflineSurviveARestart(t *testing.T) {
	addr := freeAddr(t)
	stop := startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "one\n"})
	stop()
	eventually(t, 5*time.Second, "disconnect", func() bool { return !a.status().ServerConnected })
	a.write("n.txt", "two\n")
	time.Sleep(400 * time.Millisecond)
	a.stop()
	startServer(t, addr)
	b.waitConnected()
	room(t, addr, a.dir)
	eventually(t, 6*time.Second, "offline edit", func() bool { return b.read("n.txt") == "two\n" })
}

// What git changed while the daemon was stopped reaches teammates through git. Uncommitted
// edits are still sent.
func TestPullWhileStoppedIsNotSent(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	origin := t.TempDir()
	git(t, origin, "init", "-q", "-b", "main")
	o := &node{t: t, dir: origin}
	o.write("pulled.txt", "old\n")
	o.write("edited.txt", "old\n")
	git(t, origin, "add", ".")
	git(t, origin, "commit", "-qm", "first")
	clone := func() *node {
		dir := filepath.Join(t.TempDir(), "c")
		git(t, origin, "clone", "-q", origin, dir)
		return room(t, addr, dir)
	}
	a, b := clone(), clone()
	time.Sleep(300 * time.Millisecond)
	a.stop()

	o.write("pulled.txt", "new\n")
	git(t, origin, "commit", "-qam", "second")
	git(t, a.dir, "pull", "-q")
	a.write("edited.txt", "mine\n")
	room(t, addr, a.dir)
	eventually(t, 6*time.Second, "the edit", func() bool { return b.read("edited.txt") == "mine\n" })
	time.Sleep(500 * time.Millisecond)
	if got := b.read("pulled.txt"); got != "old\n" {
		t.Fatalf("pulled.txt = %q; the pull was sent", got)
	}
}

func TestUnresolvedConflictSurvivesARestart(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "v = 0\n"})
	a.write("n.txt", "v = 1\n")
	b.write("n.txt", "v = 2\n")
	eventually(t, 6*time.Second, "conflict", func() bool {
		return len(a.status().ShadowConflicts) == 1 && len(b.status().ShadowConflicts) == 1
	})
	a.stop()
	a = room(t, addr, a.dir)
	time.Sleep(700 * time.Millisecond)
	if len(a.status().ShadowConflicts) != 1 || a.read("n.txt") != "v = 1\n" || b.read("n.txt") != "v = 2\n" {
		t.Fatalf("a=%q b=%q conflicts=%+v", a.read("n.txt"), b.read("n.txt"), a.status().ShadowConflicts)
	}
	var res protocol.ResolveConflictResponse
	a.call(protocol.MsgResolveConflict, protocol.ResolveConflictRequest{FilePath: "n.txt", Strategy: "accept_remote"}, &res)
	if !res.Resolved || a.read("n.txt") != "v = 2\n" {
		t.Fatalf("%+v, %q", res, a.read("n.txt"))
	}
}

func TestOutdatedTeammateIsReported(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a := room(t, addr, t.TempDir())
	if w := a.status().Warning; w != "" {
		t.Fatalf("unexpected warning %q", w)
	}
	conn, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// What a 1.4 daemon sends: no protocol version.
	reg, _ := protocol.NewEnvelope(protocol.MsgRegister, "r", a.status().WorkspaceID, "old", nil,
		protocol.RegisterRequest{NodeID: "old", WorkspaceID: a.status().WorkspaceID, Developer: "grace", Agent: "x"})
	if err := conn.WriteJSON(reg); err != nil {
		t.Fatal(err)
	}
	eventually(t, 3*time.Second, "warning", func() bool {
		return strings.Contains(a.status().Warning, "grace") && strings.Contains(a.status().Warning, "older than 1.5")
	})
	conn.Close()
	eventually(t, 3*time.Second, "warning to go away", func() bool { return a.status().Warning == "" })
}
