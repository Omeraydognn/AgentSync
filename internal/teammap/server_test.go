package teammap

import (
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func TestOnlyThePageWithTheKeyGetsTheData(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(ln, "demo", func(context.Context) (protocol.TeamView, error) {
		return protocol.TeamView{Members: []protocol.TeamMember{{Developer: "only-in-the-data"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Serve(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()

	base, key, _ := strings.Cut(s.URL(), "/#")
	get := func(method, path, host, key string) (int, string, http.Header) {
		req, _ := http.NewRequest(method, base+path, nil)
		if host != "" {
			req.Host = host
		}
		if key != "" {
			req.Header.Set("X-AgentSync-Key", key)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b), resp.Header
	}
	for _, tt := range []struct {
		name, method, path, host, key string
		want                          int
	}{
		{"page", "GET", "/", "", "", 200},
		{"script", "GET", "/map.js", "", "", 200},
		{"drawings", "GET", "/art.js", "", "", 200},
		{"style", "GET", "/map.css", "", "", 200},
		{"data", "GET", "/api/team", "", key, 200},
		{"data without key", "GET", "/api/team", "", "", 401},
		{"data with wrong key", "GET", "/api/team", "", strings.Repeat("0", len(key)), 401},
		{"DNS rebinding", "GET", "/api/team", "evil.example", key, 403},
		{"other method", "POST", "/api/team", "", key, 405},
		{"unknown path", "GET", "/server.go", "", key, 404},
	} {
		code, body, h := get(tt.method, tt.path, tt.host, tt.key)
		if code != tt.want {
			t.Errorf("%s: got %d, want %d", tt.name, code, tt.want)
		}
		if strings.Contains(body, "only-in-the-data") != (tt.name == "data") {
			t.Errorf("%s: wrong body (%d bytes)", tt.name, len(body))
		}
		if strings.Contains(body, key) {
			t.Errorf("%s: the answer contains the key", tt.name)
		}
		if h.Get("Access-Control-Allow-Origin") != "" || !strings.Contains(h.Get("Content-Security-Policy"), "default-src 'none'") {
			t.Errorf("%s: headers %v", tt.name, h)
		}
	}
}

// The page forbids inline scripts and styles, so none may creep in.
func TestPageHasNothingInline(t *testing.T) {
	for _, f := range []string{"web/map.html", "web/art.js"} {
		b, err := web.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{` style="`, " onclick=", "<style"} {
			if strings.Contains(string(b), bad) {
				t.Errorf("%s contains %q", f, bad)
			}
		}
	}
}
