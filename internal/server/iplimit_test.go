package server

import (
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func dialFrom(t *testing.T, s *Server, ip, token string) (*websocket.Conn, int) {
	t.Helper()
	h := http.Header{"X-Forwarded-For": {"203.0.113.99, " + ip}} // the first entry is made up
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	conn, resp, err := websocket.DefaultDialer.Dial("ws://"+s.Addr()+"/ws", h)
	if err != nil {
		if resp == nil {
			t.Fatal(err)
		}
		return nil, resp.StatusCode
	}
	t.Cleanup(func() { conn.Close() })
	return conn, resp.StatusCode
}

func TestOneAddressCannotUseUpTheServer(t *testing.T) {
	s := start(t, Config{MaxConnsPerIP: 3, ClientIPHeader: "X-Forwarded-For", AuthToken: "secret"})
	var first *websocket.Conn
	for i := 0; i < 3; i++ {
		c, code := dialFrom(t, s, "198.51.100.1", "")
		if c == nil {
			t.Fatalf("connection %d refused with %d", i, code)
		}
		if first == nil {
			first = c
		}
	}
	if c, code := dialFrom(t, s, "198.51.100.1", ""); c != nil || code != http.StatusTooManyRequests {
		t.Fatalf("fourth connection: %d", code)
	}
	if c, code := dialFrom(t, s, "198.51.100.2", ""); c == nil {
		t.Fatalf("another address was refused with %d", code)
	}
	// Whoever knows the token belongs to the team, which may share one office address.
	for i := 0; i < 5; i++ {
		if c, code := dialFrom(t, s, "198.51.100.1", "secret"); c == nil {
			t.Fatalf("teammate refused with %d", code)
		}
	}
	first.Close()
	for i := 0; ; i++ {
		if c, _ := dialFrom(t, s, "198.51.100.1", ""); c != nil {
			break
		}
		if i > 100 {
			t.Fatal("a closed connection still counts")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNewConnectionsPerAddressAreRateLimited(t *testing.T) {
	l, now := newIPLimiter(10), time.Now()
	from := netip.MustParsePrefix("198.51.100.1/32")
	attempt := func() bool {
		release, ok := l.admit(from, now)
		if ok {
			release()
		}
		return ok
	}
	for i := 0; i < 20; i++ {
		if !attempt() {
			t.Fatalf("attempt %d refused", i)
		}
	}
	if attempt() {
		t.Fatal("no rate limit")
	}
	now = now.Add(time.Minute)
	if !attempt() {
		t.Fatal("the limit never ends")
	}
	l.sweep(now.Add(time.Hour))
	if len(l.usage) != 0 {
		t.Fatal("addresses are remembered forever")
	}
}

func TestClientNetwork(t *testing.T) {
	for _, c := range []struct{ remote, header, value, want string }{
		{"198.51.100.7:1", "", "", "198.51.100.7/32"},
		{"198.51.100.7:1", "", "9.9.9.9", "198.51.100.7/32"}, // not configured, not trusted
		{"[2001:db8:1:2:3::4]:1", "", "", "2001:db8:1:2::/64"},
		{"[::ffff:198.51.100.7]:1", "", "", "198.51.100.7/32"},
		{"10.0.0.1:1", "", "9.9.9.9", ""}, // a proxy nobody told us about
		{"127.0.0.1:1", "", "", ""},
		{"10.0.0.1:1", "X-Forwarded-For", "1.1.1.1, 9.9.9.9", "9.9.9.9/32"},
		{"10.0.0.1:1", "X-Forwarded-For", "rubbish", ""},
		{"10.0.0.1:1", "X-Forwarded-For", "", ""},
	} {
		r := &http.Request{RemoteAddr: c.remote, Header: http.Header{}}
		if c.value != "" {
			r.Header.Set("X-Forwarded-For", c.value)
		}
		got, ok := clientNetwork(r, c.header)
		if ok != (c.want != "") || (ok && got.String() != c.want) {
			t.Errorf("%+v: got %v, %v", c, got, ok)
		}
	}
}
