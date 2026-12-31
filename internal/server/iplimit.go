package server

import (
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// ipLimiter keeps one address from using up the server: it limits the connections open at a
// time, and new connections to about as many per minute.
type ipLimiter struct {
	max int

	mu    sync.Mutex
	usage map[netip.Prefix]*ipUsage
}

type ipUsage struct {
	open   int
	tokens float64 // new connections allowed right now, at most twice the limit
	last   time.Time
}

func newIPLimiter(max int) *ipLimiter {
	return &ipLimiter{max: max, usage: make(map[netip.Prefix]*ipUsage)}
}

func (l *ipLimiter) refill(u *ipUsage, now time.Time) {
	u.tokens = min(float64(2*l.max), u.tokens+now.Sub(u.last).Minutes()*float64(l.max))
	u.last = now
}

// admit counts a new connection. If ok, release must be called when it ends.
func (l *ipLimiter) admit(from netip.Prefix, now time.Time) (release func(), ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.usage[from]
	if u == nil {
		u = &ipUsage{tokens: float64(2 * l.max), last: now}
		l.usage[from] = u
	}
	l.refill(u, now)
	if u.open >= l.max || u.tokens < 1 {
		return nil, false
	}
	u.tokens--
	u.open++
	return func() {
		l.mu.Lock()
		u.open--
		l.mu.Unlock()
	}, true
}

// sweep forgets addresses that are not connected and have not been for a while.
func (l *ipLimiter) sweep(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for from, u := range l.usage {
		if l.refill(u, now); u.open == 0 && u.tokens >= float64(2*l.max) {
			delete(l.usage, from)
		}
	}
}

// clientNetwork returns the address a request comes from; for IPv6 the /64 network, which is
// what a single customer gets. It returns false if the address cannot be told.
//
// header names the header in which a trusted proxy passes the address on. A proxy appends to
// X-Forwarded-For, so only the last entry is its own; the others can be made up. Without the
// header, a private address may well be a proxy in front of everybody, so it does not count.
func clientNetwork(r *http.Request, header string) (netip.Prefix, bool) {
	if header != "" {
		if values := r.Header.Values(header); len(values) > 0 {
			last := values[len(values)-1]
			last = last[strings.LastIndex(last, ",")+1:]
			if addr, err := netip.ParseAddr(strings.TrimSpace(last)); err == nil {
				return networkOf(addr), true
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netip.Prefix{}, false
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Prefix{}, false
	}
	addr = addr.Unmap()
	if addr.IsPrivate() || addr.IsLoopback() || addr.IsLinkLocalUnicast() || carrierNAT.Contains(addr) {
		return netip.Prefix{}, false
	}
	return networkOf(addr), true
}

// carrierNAT is shared address space that hosting providers also use internally.
var carrierNAT = netip.MustParsePrefix("100.64.0.0/10")

func networkOf(addr netip.Addr) netip.Prefix {
	addr = addr.Unmap().WithZone("")
	bits := 32
	if addr.Is6() {
		bits = 64
	}
	p, _ := addr.Prefix(bits)
	return p
}
