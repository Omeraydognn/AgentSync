package daemon

import (
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	OriginRemote = "remote"
	OriginLocal  = "local"
)

type guardEntry struct {
	Hash      string
	Origin    string
	ExpiresAt time.Time
}

// LoopGuard prevents infinite sync echo loops by caching SHA-256 hashes of
// remote-origin patches applied to local disk. When fsnotify fires for those
// writes, LoopGuard suppresses re-broadcasting them back to the server.
type LoopGuard struct {
	mu    sync.Mutex
	ttl   time.Duration
	cache map[string]guardEntry
	nowFn func() time.Time
}

// NewLoopGuard creates a LoopGuard with the given suppression TTL (default 10s).
func NewLoopGuard(ttl time.Duration) *LoopGuard {
	if ttl <= 0 {
		ttl = 10 * time.Second
	}
	return &LoopGuard{
		ttl:   ttl,
		cache: make(map[string]guardEntry),
		nowFn: time.Now,
	}
}

// HashBytes computes the hex-encoded SHA-256 hash of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// MarkRemote records that filePath was just written with contentHash from a remote peer.
func (g *LoopGuard) MarkRemote(filePath, contentHash string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowFn()
	g.pruneLocked(now)
	key := protocol.NormalizeFilePath(filePath)
	g.cache[key] = guardEntry{
		Hash:      contentHash,
		Origin:    OriginRemote,
		ExpiresAt: now.Add(g.ttl),
	}
}

// ShouldSuppress reports true if a filesystem event for filePath with contentHash
// matches a recent remote-origin write and therefore must not be echoed back.
func (g *LoopGuard) ShouldSuppress(filePath, contentHash string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.nowFn()
	g.pruneLocked(now)
	key := protocol.NormalizeFilePath(filePath)
	entry, ok := g.cache[key]
	if !ok {
		return false
	}
	return entry.Origin == OriginRemote && entry.Hash == contentHash && entry.ExpiresAt.After(now)
}

func (g *LoopGuard) pruneLocked(now time.Time) {
	for k, e := range g.cache {
		if !e.ExpiresAt.After(now) {
			delete(g.cache, k)
		}
	}
}
