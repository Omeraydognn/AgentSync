// Package teammap serves the live team map: a local web page that shows which teammate's agent
// works on which file. It runs on this machine because the coordination server cannot read
// what it shows.
package teammap

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

//go:embed web
var web embed.FS

// Fetch returns the current state of the team.
type Fetch func(context.Context) (protocol.TeamView, error)

// Server is a running team map.
type Server struct {
	ln      net.Listener
	host    string
	key     string
	project string
	fetch   Fetch
}

// New prepares a map on ln, which must listen on a loopback address.
func New(ln net.Listener, project string, fetch Fetch) (*Server, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return nil, err
	}
	return &Server{ln: ln, host: ln.Addr().String(), key: hex.EncodeToString(b[:]), project: project, fetch: fetch}, nil
}

// URL is the address to open. The key is in the fragment, which browsers do not send.
func (s *Server) URL() string { return "http://" + s.host + "/#" + s.key }

// Serve runs until ctx is cancelled.
func (s *Server) Serve(ctx context.Context) error {
	srv := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 16 << 10}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	if err := srv.Serve(s.ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

var pages = map[string]struct{ file, mime string }{
	"/":        {"web/map.html", "text/html; charset=utf-8"},
	"/map.css": {"web/map.css", "text/css; charset=utf-8"},
	"/map.js":  {"web/map.js", "text/javascript; charset=utf-8"},
	"/art.js":  {"web/art.js", "text/javascript; charset=utf-8"},
}

// ServeHTTP lets only this page read the data. Other programs and web sites in the same
// browser can reach the port, but they do not have the key; checking the host name keeps out
// sites that point their own name at 127.0.0.1.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	if r.Host != s.host {
		http.Error(w, "unknown host", http.StatusForbidden)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == "/api/team" {
		s.serveTeam(w, r)
		return
	}
	page, ok := pages[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, err := web.ReadFile(page.file)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	h.Set("Content-Type", page.mime)
	_, _ = w.Write(body)
}

func (s *Server) serveTeam(w http.ResponseWriter, r *http.Request) {
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-AgentSync-Key")), []byte(s.key)) != 1 {
		http.Error(w, "missing or wrong key", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	view, err := s.fetch(ctx)
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(struct {
		Project string `json:"project"`
		protocol.TeamView
	}{s.project, view})
}
