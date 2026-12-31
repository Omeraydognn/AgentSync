package daemon_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/daemon"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func room(t *testing.T, addr string, dir string) *node {
	n := startNode(t, addr, dir, false)
	n.waitConnected()
	return n
}

func TestLateJoinerReceivesUncommittedChanges(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "one\n"})
	a.write("n.txt", "one\ntwo\n")
	eventually(t, 5*time.Second, "first edit", func() bool { return b.read("n.txt") == "one\ntwo\n" })
	a.write("new.txt", "new\n")
	eventually(t, 5*time.Second, "new file", func() bool { return b.read("new.txt") == "new\n" })

	c := t.TempDir()
	_ = os.WriteFile(filepath.Join(c, "n.txt"), []byte("one\n"), 0o644)
	n := room(t, addr, c)
	eventually(t, 5*time.Second, "history", func() bool { return n.read("n.txt") == "one\ntwo\n" && n.read("new.txt") == "new\n" })
}

// git has moved past everything the room remembers; old changes must not come back.
func TestLateJoinerWithNewerCheckoutKeepsIt(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "one\n"})
	a.write("n.txt", "one\nbad idea\n")
	a.write("gone.txt", "temporary\n")
	eventually(t, 5*time.Second, "edits", func() bool { return b.read("n.txt") == "one\nbad idea\n" && b.read("gone.txt") != "" })

	c := t.TempDir()
	git(t, c, "init", "-q", "-b", "main")
	n := &node{t: t, dir: c}
	n.write("gone.txt", "temporary\n")
	git(t, c, "add", ".")
	git(t, c, "commit", "-qm", "add")
	git(t, c, "rm", "-q", "gone.txt")
	n.write("n.txt", "one\ngood idea\n")
	git(t, c, "add", ".")
	git(t, c, "commit", "-qm", "newer")
	n = room(t, addr, c)
	time.Sleep(time.Second)
	if got := n.read("n.txt"); got != "one\ngood idea\n" {
		t.Errorf("n.txt = %q", got)
	}
	if n.read("gone.txt") != "" {
		t.Error("a deleted file came back")
	}
	if len(n.status().ShadowConflicts) != 0 {
		t.Error("unexpected conflict")
	}
}

func TestConflictIsReportedAndConvergesAfterKeepLocal(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "top\nvalue = 0\nend\n"})
	a.write("n.txt", "top\nvalue = 1\nend\n")
	b.write("n.txt", "top\nvalue = 2\nend\n")
	eventually(t, 6*time.Second, "conflict on both sides", func() bool {
		return len(a.status().ShadowConflicts) == 1 && len(b.status().ShadowConflicts) == 1
	})
	if a.read("n.txt") != "top\nvalue = 1\nend\n" || b.read("n.txt") != "top\nvalue = 2\nend\n" {
		t.Fatal("a conflict must leave local files alone")
	}
	var res protocol.ResolveConflictResponse
	b.call(protocol.MsgResolveConflict, protocol.ResolveConflictRequest{FilePath: "n.txt", Strategy: "accept_remote"}, &res)
	a.call(protocol.MsgResolveConflict, protocol.ResolveConflictRequest{FilePath: "n.txt", Strategy: "keep_local"}, &res)
	if !res.Resolved {
		t.Fatalf("not resolved: %+v", res)
	}
	eventually(t, 6*time.Second, "convergence", func() bool {
		return a.read("n.txt") == b.read("n.txt") && b.read("n.txt") == "top\nvalue = 1\nend\n"
	})
}

// The old echo guard dropped a real edit that restored earlier content within ten seconds.
func TestUndoRightAfterRemoteEditIsSent(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "one\n"})
	a.write("n.txt", "two\n")
	eventually(t, 5*time.Second, "edit", func() bool { return b.read("n.txt") == "two\n" })
	b.write("n.txt", "one\n")
	eventually(t, 5*time.Second, "undo", func() bool { return a.read("n.txt") == "one\n" })
	a.write("n.txt", "two\n")
	eventually(t, 5*time.Second, "redo", func() bool { return b.read("n.txt") == "two\n" })
}

func TestDeleteIsSyncedAndBackedUp(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"d/n.txt": "precious\n", "keep.txt": "k\n"})
	_ = os.RemoveAll(filepath.Join(a.dir, "d"))
	eventually(t, 5*time.Second, "deletion", func() bool { _, err := os.Stat(filepath.Join(b.dir, "d/n.txt")); return os.IsNotExist(err) })
	found := false
	_ = filepath.WalkDir(filepath.Join(b.dir, ".agentsync", "trash"), func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			data, _ := os.ReadFile(p)
			found = found || string(data) == "precious\n"
		}
		return nil
	})
	if !found {
		t.Error("no backup of the deleted file")
	}
}

func TestLockedFileIsHeldBackUntilRelease(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"p.go": twoFuncs})
	var lock protocol.AcquireLockResponse
	a.call(protocol.MsgAcquireLock, protocol.AcquireLockRequest{FilePath: "p.go", SymbolName: "A", Intent: "x"}, &lock)
	if !lock.Granted {
		t.Fatalf("not granted: %+v", lock)
	}
	var denied protocol.AcquireLockResponse
	b.call(protocol.MsgAcquireLock, protocol.AcquireLockRequest{FilePath: "p.go", SymbolName: "A"}, &denied)
	if denied.Granted || denied.BlockingLock == nil {
		t.Fatalf("second lock must be denied: %+v", denied)
	}
	edited := strings.Replace(twoFuncs, "return 0", "return 7", 1)
	a.write("p.go", edited)
	time.Sleep(700 * time.Millisecond)
	if b.read("p.go") != twoFuncs {
		t.Fatal("a half-finished edit was sent while the file was locked")
	}
	var rel protocol.ReleaseLockResponse
	a.call(protocol.MsgReleaseLock, protocol.ReleaseLockRequest{FilePath: "p.go", SymbolName: "A", Summary: "seven"}, &rel)
	if !rel.Released {
		t.Fatalf("not released: %+v", rel)
	}
	eventually(t, 5*time.Second, "released edit", func() bool { return b.read("p.go") == edited })
	b.call(protocol.MsgAcquireLock, protocol.AcquireLockRequest{FilePath: "p.go", SymbolName: "A"}, &denied)
	if !denied.Granted {
		t.Fatalf("lock must be free again: %+v", denied)
	}

	// force_unlock must also send what the lock held back.
	b.write("p.go", twoFuncs)
	var fu protocol.ForceUnlockResponse
	b.call(protocol.MsgForceUnlock, protocol.ForceUnlockRequest{AllOwned: true}, &fu)
	eventually(t, 5*time.Second, "edit after force unlock", func() bool { return a.read("p.go") == twoFuncs })
}

func TestRemoteChangeCannotEscapeThroughSymlink(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, nil)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(b.dir, "link")); err != nil {
		t.Skip(err)
	}
	a.write("link/pwned.txt", "x\n")
	a.write("ok.txt", "ok\n")
	eventually(t, 5*time.Second, "ok.txt", func() bool { return b.read("ok.txt") == "ok\n" })
	time.Sleep(300 * time.Millisecond)
	if entries, _ := os.ReadDir(outside); len(entries) != 0 {
		t.Fatalf("wrote outside the workspace: %v", entries)
	}
}

// Somebody who can talk to the server but does not have the key must not be able to change files.
func TestUnauthenticatedChangesAreRefused(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "one\n"})
	ws := a.status().WorkspaceID

	conn, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	send := func(typ protocol.MessageType, payload any) {
		env, _ := protocol.NewEnvelope(typ, "r", ws, "evil", nil, payload)
		if err := conn.WriteJSON(env); err != nil {
			t.Fatal(err)
		}
	}
	send(protocol.MsgRegister, protocol.RegisterRequest{NodeID: "evil", WorkspaceID: ws, Protocol: protocol.SyncProtocol})
	send(protocol.MsgPatchBroadcast, protocol.PatchRecord{ID: "e1", FilePath: "n.txt", Bundle: &protocol.SecretPatchBundle{Content: "evil\n"}, Content: "evil\n"})
	send(protocol.MsgPatchBroadcast, protocol.PatchRecord{ID: "e2", FilePath: "n.txt", Deleted: true})

	// Replay a genuine encrypted change under a different name.
	a.write("n.txt", "one\ntwo\n")
	eventually(t, 5*time.Second, "genuine edit", func() bool { return b.read("n.txt") == "one\ntwo\n" })
	var genuine protocol.PatchRecord
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for genuine.EncryptedPayload == "" {
		var env protocol.Envelope
		if err := conn.ReadJSON(&env); err != nil {
			t.Fatal(err)
		}
		if env.Type == protocol.MsgPatchBroadcast {
			_ = env.DecodePayload(&genuine)
		}
	}
	genuine.ID, genuine.FilePath = "e3", "moved.sh"
	send(protocol.MsgPatchBroadcast, genuine)
	time.Sleep(500 * time.Millisecond)
	if b.read("moved.sh") != "" || b.read("n.txt") != "one\ntwo\n" {
		t.Fatal("a forged change was applied")
	}
}

func TestManyRapidEditsConverge(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, nil)
	for i := 0; i < 300; i++ {
		a.write("f"+string(rune('a'+i%26))+".txt", strings.Repeat("x", i)+"\n")
		if i%3 == 0 {
			time.Sleep(5 * time.Millisecond)
		}
	}
	eventually(t, 15*time.Second, "all files to match", func() bool {
		for c := 'a'; c <= 'z'; c++ {
			if a.read("f"+string(c)+".txt") != b.read("f"+string(c)+".txt") {
				return false
			}
		}
		return a.status().PendingChanges == 0
	})
}

func TestPassphraseIsRequiredInAdditionToTheInviteCode(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a := room(t, addr, t.TempDir())
	n := &node{t: t, dir: t.TempDir()}
	d, err := daemon.New(daemon.Config{
		WorkspaceRoot: n.dir, InviteCode: "ASYNC-7K4M-9P2X-Q8R3-T5V2", E2EEKey: "secret", ServerURL: "ws://" + addr + "/ws",
		SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("as-%d-key.sock", os.Getpid())), Logger: quiet,
	})
	if err != nil {
		t.Fatal(err)
	}
	n.d = d
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = d.Run(ctx) }()
	defer func() { cancel(); <-done }()
	n.waitConnected()
	n.write("n.txt", "secret\n")
	eventually(t, 5*time.Second, "a readable error", func() bool { return strings.Contains(a.status().LastError, "cannot read a change") })
	if a.read("n.txt") != "" {
		t.Fatal("the passphrase was ignored")
	}
}
