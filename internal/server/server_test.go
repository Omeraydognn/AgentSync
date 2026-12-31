package server

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func start(t *testing.T, cfg Config) *Server {
	t.Helper()
	cfg.ListenAddr = "127.0.0.1:0"
	cfg.Logger = log.New(io.Discard, "", 0)
	s := New(cfg)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.Start(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	for i := 0; s.Addr() == cfg.ListenAddr; i++ {
		if i > 300 {
			t.Fatal("server did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	return s
}

type client struct {
	t    *testing.T
	conn *websocket.Conn
	node string
	ack  protocol.RegisterResponse
	got  []protocol.PatchRecord // replayed on connect
}

func dial(t *testing.T, s *Server) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial("ws://"+s.Addr()+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func join(t *testing.T, s *Server, node string, change func(*protocol.RegisterRequest)) *client {
	t.Helper()
	c := &client{t: t, conn: dial(t, s), node: node}
	req := protocol.RegisterRequest{NodeID: node, WorkspaceID: "room", Developer: node, Protocol: protocol.SyncProtocol}
	if change != nil {
		change(&req)
	}
	c.send(protocol.MsgRegister, "reg", req)
	c.until(protocol.MsgRegisterAck, &c.ack)
	for {
		env := c.read()
		if env.Type == protocol.MsgSyncReady {
			return c
		}
		var p protocol.PatchRecord
		_ = env.DecodePayload(&p)
		c.got = append(c.got, p)
	}
}

func (c *client) send(typ protocol.MessageType, id string, payload any) {
	c.t.Helper()
	env, _ := protocol.NewEnvelope(typ, id, "room", c.node, nil, payload)
	if err := c.conn.WriteJSON(env); err != nil {
		c.t.Fatal(err)
	}
}

func (c *client) read() (env protocol.Envelope) {
	c.t.Helper()
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := c.conn.ReadJSON(&env); err != nil {
		c.t.Fatalf("%s: %v", c.node, err)
	}
	return env
}

func (c *client) until(typ protocol.MessageType, out any) {
	c.t.Helper()
	for {
		if env := c.read(); env.Type == typ {
			if err := env.DecodePayload(out); err != nil {
				c.t.Fatal(err)
			}
			return
		}
	}
}

func (c *client) patch(id string) (ack protocol.PatchAck) {
	c.t.Helper()
	c.send(protocol.MsgPatchBroadcast, id, protocol.PatchRecord{ID: id, FilePath: "a.txt", EncryptedPayload: "v2:" + id})
	c.until(protocol.MsgPatchAck, &ack)
	return ack
}

func TestReconnectReplaysExactlyWhatWasMissed(t *testing.T) {
	s := start(t, Config{})
	a, b := join(t, s, "a", nil), join(t, s, "b", nil)
	a.patch("p1")
	var seen protocol.PatchRecord
	b.until(protocol.MsgPatchBroadcast, &seen)
	b.conn.Close()
	a.patch("p2")
	a.patch("p3")
	b = join(t, s, "b", func(r *protocol.RegisterRequest) { r.Epoch, r.LastSeq = b.ack.Epoch, seen.Seq })
	if len(b.got) != 2 || b.got[0].ID != "p2" || b.got[1].ID != "p3" || b.ack.HistoryGap {
		t.Fatalf("got %d patches, gap=%v: %+v", len(b.got), b.ack.HistoryGap, b.got)
	}
}

func TestRetriedPatchIsStoredOnce(t *testing.T) {
	s := start(t, Config{})
	a, b := join(t, s, "a", nil), join(t, s, "b", nil)
	if first, again := a.patch("p1"), a.patch("p1"); first.Seq != again.Seq {
		t.Fatalf("retry got a new position: %d, %d", first.Seq, again.Seq)
	}
	a.patch("p2")
	var p1, p2 protocol.PatchRecord
	b.until(protocol.MsgPatchBroadcast, &p1)
	b.until(protocol.MsgPatchBroadcast, &p2)
	if p1.ID != "p1" || p2.ID != "p2" {
		t.Fatalf("got %s, %s", p1.ID, p2.ID)
	}
}

func TestHistoryGapIsReported(t *testing.T) {
	s := start(t, Config{HistoryBytes: 1500}) // room for two small patches
	a := join(t, s, "a", nil)
	for i := 0; i < 6; i++ {
		a.patch(fmt.Sprint("p", i))
	}
	b := join(t, s, "b", func(r *protocol.RegisterRequest) { r.Epoch, r.LastSeq = a.ack.Epoch, 1 })
	if !b.ack.HistoryGap || len(b.got) == 0 || len(b.got) >= 5 {
		t.Fatalf("gap=%v, replayed=%d", b.ack.HistoryGap, len(b.got))
	}
	c := join(t, s, "c", func(r *protocol.RegisterRequest) { r.Epoch = "another server life" })
	if !c.ack.HistoryGap {
		t.Fatal("a different epoch must be reported as a gap")
	}
	if m := s.locks.Metrics(); m.HistoryBytes > 1500 {
		t.Fatalf("history uses %d bytes", m.HistoryBytes)
	}
}

func TestReplacedConnectionDoesNotRemoveThePeer(t *testing.T) {
	s := start(t, Config{})
	old := join(t, s, "a", nil)
	old.send(protocol.MsgAcquireLock, "l", protocol.AcquireLockRequest{FilePath: "x.go"})
	var lock protocol.AcquireLockResponse
	old.until(protocol.MsgAcquireLockResp, &lock)
	join(t, s, "a", nil)
	for { // the server closes the old connection
		_ = old.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		if _, _, err := old.conn.ReadMessage(); err != nil {
			if !websocket.IsCloseError(err, websocket.ClosePolicyViolation) {
				t.Fatalf("old connection: %v", err)
			}
			break
		}
	}
	time.Sleep(100 * time.Millisecond)
	if p := s.locks.Pulse("room"); len(p.ActiveAgents) != 1 || len(p.ActiveLocks) != 1 {
		t.Fatalf("peers=%d locks=%d", len(p.ActiveAgents), len(p.ActiveLocks))
	}
}

func TestSenderIdentityCannotBeForged(t *testing.T) {
	s := start(t, Config{})
	evil, b := join(t, s, "evil", nil), join(t, s, "b", nil)
	evil.send(protocol.MsgPatchBroadcast, "p", protocol.PatchRecord{ID: "p", FilePath: "a.txt", OwnerNodeID: "b", Developer: "b", Content: "plain", UnifiedDiff: "plain"})
	var got protocol.PatchRecord
	b.until(protocol.MsgPatchBroadcast, &got)
	if got.OwnerNodeID != "evil" || got.Developer != "evil" {
		t.Fatalf("forged identity relayed: %+v", got)
	}
	if got.Content != "" || got.UnifiedDiff != "" {
		t.Fatal("plaintext code must be stripped by default")
	}
	evil.send(protocol.MsgPatchBroadcast, "q", protocol.PatchRecord{ID: "q", FilePath: "../../etc/passwd"})
	var e protocol.ErrorPayload
	evil.until(protocol.MsgError, &e)
}

func TestSlowClientDoesNotBlockTheRoom(t *testing.T) {
	old := maxQueuedBytes
	t.Cleanup(func() { maxQueuedBytes = old }) // runs after the server has stopped
	maxQueuedBytes = 4 << 20
	s := start(t, Config{})
	a, b := join(t, s, "a", nil), join(t, s, "b", nil)
	join(t, s, "asleep", nil) // never reads again
	const n = 60
	payload := strings.Repeat("x", 256<<10)
	begin := time.Now()
	go func() {
		for i := 0; i < n; i++ {
			env, _ := protocol.NewEnvelope(protocol.MsgPatchBroadcast, "", "room", "a", nil, protocol.PatchRecord{ID: fmt.Sprint(i), FilePath: "a.txt", EncryptedPayload: payload})
			_ = a.conn.WriteJSON(env)
		}
	}()
	var last uint64
	for last < n {
		var p protocol.PatchRecord
		b.until(protocol.MsgPatchBroadcast, &p)
		if p.Seq != last+1 {
			t.Fatalf("out of order: %d after %d", p.Seq, last)
		}
		last = p.Seq
	}
	if d := time.Since(begin); d > 10*time.Second {
		t.Fatalf("took %s", d)
	}
	if s.slowDisconnects.Load() != 1 {
		t.Fatalf("slow disconnects = %d", s.slowDisconnects.Load())
	}
}

func TestHeartbeatCannotKeepALockForever(t *testing.T) {
	m := NewLockManager(0)
	now := time.Now().UTC()
	m.nowFn = func() time.Time { return now }
	if _, _, err := m.RegisterPeer(protocol.RegisterRequest{NodeID: "a", WorkspaceID: "w"}, nil); err != nil {
		t.Fatal(err)
	}
	m.AcquireLock("w", "a", protocol.AcquireLockRequest{FilePath: "x.go"}, nil)
	for i := 0; i < 59; i++ {
		now = now.Add(10 * time.Second)
		m.Heartbeat("w", "a", nil)
		if ev := m.SweepExpired(now); len(ev) != 0 {
			t.Fatalf("expired too early, after %ds", (i+1)*10)
		}
	}
	now = now.Add(20 * time.Second)
	m.Heartbeat("w", "a", nil)
	if ev := m.SweepExpired(now); len(ev["w"]) != 1 {
		t.Fatal("lock outlived its limit")
	}
}

func TestLocksSurviveAShortDisconnectOnly(t *testing.T) {
	m := NewLockManager(0)
	now := time.Now().UTC()
	m.nowFn = func() time.Time { return now }
	reg := protocol.RegisterRequest{NodeID: "a", WorkspaceID: "w"}
	_, _, _ = m.RegisterPeer(reg, nil)
	m.AcquireLock("w", "a", protocol.AcquireLockRequest{FilePath: "x.go"}, nil)
	m.UnregisterPeer("w", "a", false)
	now = now.Add(10 * time.Second)
	if len(m.SweepExpired(now)) != 0 {
		t.Fatal("lock lost during the grace period")
	}
	now = now.Add(25 * time.Second)
	if len(m.SweepExpired(now)["w"]) != 1 {
		t.Fatal("lock of a dead node was kept")
	}
	m.AcquireLock("w", "a", protocol.AcquireLockRequest{FilePath: "x.go"}, nil)
	if ev := m.UnregisterPeer("w", "a", true); len(ev) != 1 {
		t.Fatal("a clean exit must release locks at once")
	}
}

func TestTokenIsRequired(t *testing.T) {
	s := start(t, Config{AuthToken: "secret"})
	if _, resp, err := websocket.DefaultDialer.Dial("ws://"+s.Addr()+"/ws", http.Header{"Authorization": {"Bearer wrong"}}); err == nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("wrong token accepted")
	}
	c := &client{t: t, conn: dial(t, s), node: "a"}
	c.send(protocol.MsgRegister, "r", protocol.RegisterRequest{NodeID: "a", WorkspaceID: "room"})
	var e protocol.ErrorPayload
	c.until(protocol.MsgError, &e)
	if e.Code != "unauthorized" {
		t.Fatalf("code %q", e.Code)
	}
	for path, want := range map[string]int{"/api/v1/overview": 401, "/api/v1/workspaces/room/pulse": 401, "/healthz": 200} {
		resp, err := http.Get("http://" + s.Addr() + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s: %d, want %d", path, resp.StatusCode, want)
		}
	}
	join(t, s, "b", func(r *protocol.RegisterRequest) { r.AuthToken = "secret" })
}

func TestOpenServerDoesNotListRooms(t *testing.T) {
	s := start(t, Config{})
	join(t, s, "a", nil)
	get := func(path string) string {
		resp, err := http.Get("http://" + s.Addr() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	if strings.Contains(get("/api/v1/overview"), `"room"`) {
		t.Fatal("room IDs of strangers are listed")
	}
	if !strings.Contains(get("/api/v1/overview?workspace=room"), `"room"`) {
		t.Fatal("a known room must be shown")
	}
}

func TestBrowsersFromOtherSitesAreRefused(t *testing.T) {
	s := start(t, Config{})
	_, resp, err := websocket.DefaultDialer.Dial("ws://"+s.Addr()+"/ws", http.Header{"Origin": {"https://evil.example"}})
	if err == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatal("cross-origin WebSocket accepted")
	}
	page, err := http.Get("http://" + s.Addr() + "/")
	if err != nil {
		t.Fatal(err)
	}
	page.Body.Close()
	if csp := page.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "unsafe-inline") {
		t.Fatalf("weak CSP: %q", csp)
	}
}

func TestShutdownTellsClientsToReconnect(t *testing.T) {
	s := New(Config{ListenAddr: "127.0.0.1:0", Logger: log.New(io.Discard, "", 0)})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Start(ctx) }()
	for s.Addr() == "127.0.0.1:0" {
		time.Sleep(5 * time.Millisecond)
	}
	c := join(t, s, "a", nil)
	cancel()
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := c.conn.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseServiceRestart) {
		t.Fatalf("got %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
