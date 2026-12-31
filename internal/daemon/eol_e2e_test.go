package daemon_test

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func crlf(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }

// mixedPair starts a teammate with LF and one with CRLF line endings in the same files.
func mixedPair(t *testing.T, addr string, files map[string]string) (unix, win *node) {
	t.Helper()
	dirs := [2]string{t.TempDir(), t.TempDir()}
	for i, dir := range dirs {
		n := &node{t: t, dir: dir}
		for name, content := range files {
			if i == 1 {
				content = crlf(content)
			}
			n.write(name, content)
		}
	}
	unix, win = startNode(t, addr, dirs[0], false), startNode(t, addr, dirs[1], false)
	unix.waitConnected()
	win.waitConnected()
	time.Sleep(300 * time.Millisecond)
	return unix, win
}

func noConflicts(t *testing.T, nodes ...*node) {
	t.Helper()
	for _, n := range nodes {
		if c := n.status().ShadowConflicts; len(c) > 0 {
			t.Fatalf("conflict on %s", c[0].FilePath)
		}
	}
}

func TestLineEndingsAreNoConflict(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	text := "one\ntwo\nthree\nfour\nfive\n"
	unix, win := mixedPair(t, addr, map[string]string{"n.txt": text, "p.go": twoFuncs, "gone.txt": "x\ny\n"})
	both := func(what, name, want string) {
		t.Helper()
		eventually(t, 8*time.Second, what, func() bool { return unix.read(name) == want && win.read(name) == crlf(want) })
		noConflicts(t, unix, win)
	}

	fromWin := strings.Replace(text, "two", "TWO", 1)
	win.write("n.txt", crlf(fromWin))
	both("edit from Windows", "n.txt", fromWin)

	fromUnix := strings.Replace(fromWin, "four", "FOUR", 1)
	unix.write("n.txt", fromUnix)
	both("edit from Unix", "n.txt", fromUnix)

	// Tools often add LF lines to a CRLF file.
	win.write("n.txt", crlf(fromUnix)+"six\n")
	eventually(t, 8*time.Second, "mixed line endings", func() bool { return unix.read("n.txt") == fromUnix+"six\n" })
	noConflicts(t, unix, win)

	// Both at once.
	a := strings.Replace(twoFuncs, "return 0", "return 111", 1)
	b := strings.Replace(twoFuncs, "func B() int {\n\treturn 0", "func B() int {\n\treturn 222", 1)
	unix.write("p.go", a)
	win.write("p.go", crlf(b))
	both("simultaneous edits", "p.go", strings.Replace(b, "return 0", "return 111", 1))

	if err := os.Remove(win.dir + "/gone.txt"); err != nil {
		t.Fatal(err)
	}
	eventually(t, 8*time.Second, "deletion", func() bool { return unix.read("gone.txt") == "" })
}

// Converting line endings is no change for teammates, and a new file arrives as it is.
func TestLineEndingsAreKept(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	unix, win := mixedPair(t, addr, map[string]string{"n.txt": "one\ntwo\n"})
	unix.write("n.txt", "one\r\ntwo\r\n")
	win.write("run.bat", "@echo off\r\necho hi\r\n")
	win.write("data.bin", "\xff\x00\r\n\n")
	unix.write("run.sh", "#!/bin/sh\necho hi\n")
	for name, want := range map[string]string{"run.bat": "@echo off\r\necho hi\r\n", "data.bin": "\xff\x00\r\n\n", "run.sh": "#!/bin/sh\necho hi\n"} {
		eventually(t, 8*time.Second, name, func() bool { return unix.read(name) == want && win.read(name) == want })
	}
	var ctx protocol.PeerContextResponse
	win.call(protocol.MsgPeerContextReq, protocol.PeerContextRequest{FilePath: "n.txt", Limit: 10}, &ctx)
	if len(ctx.RecentPatches) != 0 {
		t.Fatalf("a change of line endings was sent: %+v", ctx.RecentPatches)
	}
}

// Real conflicts are still reported, and resolving them keeps the local line endings.
func TestConflictWithDifferentLineEndings(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	unix, win := mixedPair(t, addr, map[string]string{"n.txt": "one\ntwo\nthree\n"})
	unix.write("n.txt", "one\nunix\nthree\n")
	win.write("n.txt", "one\r\nwindows\r\nthree\r\n")
	eventually(t, 8*time.Second, "the conflict", func() bool { return len(win.status().ShadowConflicts) == 1 })
	if got := win.read("n.txt"); got != "one\r\nwindows\r\nthree\r\n" {
		t.Fatalf("the local file was touched: %q", got)
	}
	shadow, err := os.ReadFile(win.status().ShadowConflicts[0].ShadowPath)
	if err != nil || string(shadow) != "one\r\nunix\r\nthree\r\n" {
		t.Fatalf("%q, %v", shadow, err)
	}
	var res protocol.ResolveConflictResponse
	win.call(protocol.MsgResolveConflict, protocol.ResolveConflictRequest{FilePath: "n.txt", Strategy: "accept_remote"}, &res)
	if got := win.read("n.txt"); !res.Resolved || got != "one\r\nunix\r\nthree\r\n" {
		t.Fatalf("%+v, %q", res, got)
	}
}

// With core.autocrlf the saved baseline comes out of git with CRLF.
func TestCRLFEditsWhileStoppedAreSent(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	t.Setenv("GIT_CONFIG_COUNT", "0") // see TestMain
	unix, win := t.TempDir(), t.TempDir()
	(&node{t: t, dir: unix}).write("n.txt", "one\ntwo\nthree\n")
	git(t, unix, "init", "-q")
	git(t, unix, "config", "core.autocrlf", "false")
	git(t, unix, "add", ".")
	git(t, unix, "commit", "-qm", "first")
	git(t, win, "clone", "-q", "-c", "core.autocrlf=true", unix, ".")

	a, b := startNode(t, addr, unix, false), startNode(t, addr, win, false)
	if got := b.read("n.txt"); got != "one\r\ntwo\r\nthree\r\n" {
		t.Fatalf("git did not convert: %q", got)
	}
	a.waitConnected()
	b.waitConnected()
	time.Sleep(2500 * time.Millisecond) // let the state be saved
	b.stop()
	a.write("n.txt", "one\ntwo\nTHREE\n")
	b.write("n.txt", "ONE\r\ntwo\r\nthree\r\n")
	time.Sleep(500 * time.Millisecond)
	b = startNode(t, addr, win, false)
	eventually(t, 20*time.Second, "both edits on both sides", func() bool {
		return a.read("n.txt") == "ONE\ntwo\nTHREE\n" && b.read("n.txt") == "ONE\r\ntwo\r\nTHREE\r\n"
	})
	noConflicts(t, a, b)
}
