package daemon_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/daemon"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
	"github.com/Omeraydognn/AgentSync/internal/server"
)

var quiet = log.New(io.Discard, "", 0)

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// startServer runs a real coordination server and returns a function that stops it and waits.
func startServer(t *testing.T, addr string) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	srv := server.New(server.Config{ListenAddr: addr, Logger: quiet})
	go func() { defer close(done); _ = srv.Start(ctx) }()
	eventually(t, 3*time.Second, "server to listen", func() bool {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			return false
		}
		_ = c.Close()
		return true
	})
	stopped := false
	stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(stop)
	return stop
}

func eventually(t *testing.T, d time.Duration, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

type node struct {
	t    *testing.T
	dir  string
	d    *daemon.Daemon
	stop func()
}

func (n *node) call(typ protocol.MessageType, payload any, out any) {
	n.t.Helper()
	req, _ := protocol.NewEnvelope(typ, "t", "", "test", nil, payload)
	resp, err := daemon.NewIPCClient(n.d.SocketPath()).Call(context.Background(), req)
	if err != nil {
		n.t.Fatal(err)
	}
	if err := resp.DecodePayload(out); err != nil {
		n.t.Fatal(err)
	}
}

func (n *node) status() (st protocol.StatusResponse) {
	req, _ := protocol.NewEnvelope(protocol.MsgStatusReq, "t", "", "test", nil, nil)
	resp, err := daemon.NewIPCClient(n.d.SocketPath()).Call(context.Background(), req)
	if err == nil {
		_ = resp.DecodePayload(&st)
	}
	return st
}

func (n *node) write(name, content string) {
	n.t.Helper()
	p := filepath.Join(n.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		n.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		n.t.Fatal(err)
	}
}

func (n *node) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(n.dir, name))
	return string(b)
}

func (n *node) waitConnected() {
	n.t.Helper()
	eventually(n.t, 20*time.Second, "daemon to connect", func() bool { return n.status().ServerConnected })
}

var nodeSeq int

func startNode(t *testing.T, addr, dir string, branchScope bool) *node {
	t.Helper()
	nodeSeq++
	d, err := daemon.New(daemon.Config{
		WorkspaceRoot: dir, InviteCode: "ASYNC-7K4M-9P2X-Q8R3-T5V2", BranchScope: branchScope,
		Developer: fmt.Sprintf("dev%d", nodeSeq), ServerURL: "ws://" + addr + "/ws",
		SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("as-%d-%d.sock", os.Getpid(), nodeSeq)), Logger: quiet,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = d.Run(ctx) }()
	n := &node{t: t, dir: dir, d: d}
	stopped := false
	n.stop = func() {
		if !stopped {
			stopped = true
			cancel()
			<-done
		}
	}
	t.Cleanup(n.stop)
	return n
}

func pair(t *testing.T, addr string, files map[string]string) (*node, *node) {
	t.Helper()
	var ns [2]*node
	for i := range ns {
		dir := t.TempDir()
		for name, c := range files {
			_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755)
			if err := os.WriteFile(filepath.Join(dir, name), []byte(c), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		ns[i] = startNode(t, addr, dir, false)
	}
	ns[0].waitConnected()
	ns[1].waitConnected()
	time.Sleep(300 * time.Millisecond) // let file watchers attach
	return ns[0], ns[1]
}

const twoFuncs = "package p\n\nfunc A() int {\n\treturn 0\n}\n\nfunc B() int {\n\treturn 0\n}\n"

// Two people save different functions of one file at the same moment, without locks.
func TestConcurrentEditsToSameFileKeepBothChanges(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"p.go": twoFuncs})
	a.write("p.go", strings.Replace(twoFuncs, "return 0", "return 111", 1))
	b.write("p.go", strings.Replace(twoFuncs, "func B() int {\n\treturn 0", "func B() int {\n\treturn 222", 1))
	time.Sleep(1500 * time.Millisecond)
	for i, n := range []*node{a, b} {
		got := n.read("p.go")
		if !strings.Contains(got, "111") || !strings.Contains(got, "222") {
			t.Errorf("node %d lost an edit:\n%s", i, got)
		}
	}
}

func TestBinaryFileArrivesIntact(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, nil)
	blob := string([]byte{0x89, 'P', 'N', 'G', 0xff, 0xfe, 0x00, 0x80, 0x01})
	a.write("logo.png", blob)
	eventually(t, 4*time.Second, "file to arrive", func() bool { return b.read("logo.png") != "" })
	if !bytes.Equal([]byte(b.read("logo.png")), []byte(blob)) {
		t.Fatalf("binary corrupted: %x", b.read("logo.png"))
	}
}

func TestEditsMadeWhileServerIsDownAreDelivered(t *testing.T) {
	addr := freeAddr(t)
	stop := startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"n.txt": "one\n"})
	stop()
	eventually(t, 10*time.Second, "disconnect", func() bool { return !a.status().ServerConnected && !b.status().ServerConnected })
	a.write("n.txt", "one\noffline edit\n")
	time.Sleep(500 * time.Millisecond)
	startServer(t, addr)
	eventually(t, 25*time.Second, "offline edit to be delivered", func() bool { return strings.Contains(b.read("n.txt"), "offline edit") })
}

func TestSecretsAndGitignoredFilesAreNeverSent(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, nil)
	_ = exec.Command("git", "-C", a.dir, "init", "-q").Run()
	a.write(".gitignore", "generated/\n")
	time.Sleep(400 * time.Millisecond)
	a.write(".env", "TOKEN=abc\n")
	a.write("generated/out.txt", "x\n")
	a.write(".mcp.json", "{}\n")
	time.Sleep(300 * time.Millisecond)
	a.write("ok.txt", "ok\n")
	eventually(t, 4*time.Second, "ok.txt", func() bool { return b.read("ok.txt") == "ok\n" })
	for _, f := range []string{".env", "generated/out.txt", ".mcp.json"} {
		if b.read(f) != "" {
			t.Errorf("%s was sent to a teammate", f)
		}
	}
}

func TestNewNestedDirectoriesAreSynced(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, nil)
	a.write("x/y/z/deep.txt", "deep\n")
	eventually(t, 5*time.Second, "nested file", func() bool { return b.read("x/y/z/deep.txt") == "deep\n" })
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

// Switching branches rewrites files; teammates who stay on the old branch must not receive them.
func TestBranchSwitchDoesNotLeakIntoOldBranch(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	mk := func() string {
		dir := t.TempDir()
		git(t, dir, "init", "-q", "-b", "main")
		_ = os.WriteFile(filepath.Join(dir, "f.txt"), []byte("main version\n"), 0o644)
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-qm", "main")
		git(t, dir, "checkout", "-qb", "feature")
		_ = os.WriteFile(filepath.Join(dir, "f.txt"), []byte("feature version\n"), 0o644)
		git(t, dir, "commit", "-qam", "feature")
		git(t, dir, "checkout", "-q", "main")
		return dir
	}
	a := startNode(t, addr, mk(), true)
	b := startNode(t, addr, mk(), true)
	a.waitConnected()
	b.waitConnected()
	time.Sleep(300 * time.Millisecond)
	git(t, a.dir, "checkout", "-q", "feature")
	time.Sleep(3 * time.Second)
	if got := b.read("f.txt"); got != "main version\n" {
		t.Fatalf("teammate on main received the feature branch: %q", got)
	}
}

func TestExecutableBitSurvivesRemoteUpdate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no executable bit")
	}
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, map[string]string{"run.sh": "#!/bin/sh\n"})
	_ = os.Chmod(filepath.Join(b.dir, "run.sh"), 0o755)
	a.write("run.sh", "#!/bin/sh\necho hi\n")
	eventually(t, 4*time.Second, "update", func() bool { return strings.Contains(b.read("run.sh"), "echo hi") })
	info, _ := os.Stat(filepath.Join(b.dir, "run.sh"))
	if info.Mode().Perm() != 0o755 {
		t.Fatalf("mode became %v", info.Mode().Perm())
	}
}

// A folder can be created inside another one just before that one is watched.
func TestQuicklyCreatedDirectoriesAreAllSynced(t *testing.T) {
	addr := freeAddr(t)
	startServer(t, addr)
	a, b := pair(t, addr, nil)
	const n = 60
	for i := 0; i < n; i++ {
		a.write(fmt.Sprintf("d%d/x/y/z/deep.txt", i), "deep\n")
		time.Sleep(time.Duration(i%7) * time.Millisecond)
	}
	missing := func() (out []int) {
		for i := 0; i < n; i++ {
			if b.read(fmt.Sprintf("d%d/x/y/z/deep.txt", i)) != "deep\n" {
				out = append(out, i)
			}
		}
		return out
	}
	// Well below the 30 seconds after which the periodic scan would find them.
	for deadline := time.Now().Add(15 * time.Second); len(missing()) > 0; time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d files were not noticed: %v", len(missing()), n, missing())
		}
	}
}
