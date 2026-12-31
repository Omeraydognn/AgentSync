package daemon

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// savedState is what the daemon remembers between runs, in .agentsync/state/: which version of
// each file teammates have, and how far the room's history was followed. With it a restart is
// like a long disconnect, and edits made in the meantime are recognised and sent.
type savedState struct {
	Room      string                    `json:"room"`
	Commit    string                    `json:"commit,omitempty"` // HEAD at the time
	Epoch     string                    `json:"epoch,omitempty"`
	LastSeq   uint64                    `json:"last_seq,omitempty"`
	SavedAt   time.Time                 `json:"saved_at"`
	Files     map[string]savedFile      `json:"files"`
	Conflicts []protocol.ShadowConflict `json:"conflicts,omitempty"`
}

// savedFile says which version of a file is its baseline and where to find it: in a git commit,
// or else in state/objects/<hash>.
type savedFile struct {
	Hash   string `json:"h"`
	Commit string `json:"c,omitempty"`
}

// stateStore writes savedState. It is used by one goroutine at a time.
type stateStore struct {
	dir  string
	last savedState
	seen map[string][]byte // the baselines that last.Files describes
}

func newStateStore(root string) *stateStore {
	return &stateStore{dir: filepath.Join(root, ".agentsync", "state")}
}

func (s *stateStore) object(hash string) string { return filepath.Join(s.dir, "objects", hash) }

func (s *stateStore) load() (st savedState, ok bool) {
	data, err := os.ReadFile(filepath.Join(s.dir, "state.json"))
	return st, err == nil && json.Unmarshal(data, &st) == nil
}

// content returns a saved baseline, or false if it cannot be restored exactly.
func (s *stateStore) content(repo *gitRepo, path string, f savedFile) ([]byte, bool) {
	data, err := os.ReadFile(s.object(f.Hash))
	if err != nil && f.Commit != "" && repo != nil {
		data, err = repo.git(nil, "cat-file", "--filters", f.Commit+":./"+path)
	}
	data = toLF(data) // git may have converted it for this computer
	return data, err == nil && HashBytes(data) == f.Hash
}

func sameSlice(a, b []byte) bool {
	return len(a) == len(b) && (len(a) == 0 || &a[0] == &b[0])
}

// saveState records the baselines if anything has changed since the last call.
func (d *Daemon) saveState() {
	s := d.state
	d.syncMu.Lock()
	defer d.syncMu.Unlock()
	if d.cfg.ServerURL == "" || d.inFlight() > 0 {
		// A baseline counts as shared only once the server has the change.
		return
	}
	next := savedState{SavedAt: time.Now().UTC(), Files: make(map[string]savedFile), Conflicts: d.shadow.Conflicts()}
	d.mu.RLock()
	next.Room, next.Epoch, next.LastSeq = d.cfg.WorkspaceID, d.epoch, d.lastSeq
	d.mu.RUnlock()
	if repo := d.repo(); repo != nil {
		next.Commit = repo.commit
	}

	baselines := d.shadow.snapshots()
	newRoom := s.seen == nil || next.Room != s.last.Room
	var edits map[string]bool
	if newRoom && d.repo() != nil {
		edits = d.repo().localEdits()
	}
	changed := newRoom || next.Commit != s.last.Commit || next.Epoch != s.last.Epoch || next.LastSeq != s.last.LastSeq ||
		len(baselines) != len(s.last.Files) || !sameConflicts(next.Conflicts, s.last.Conflicts)
	objects := false
	for path, data := range baselines {
		old, had := s.last.Files[path]
		if had && !newRoom && sameSlice(data, s.seen[path]) {
			next.Files[path] = old
			continue
		}
		f := savedFile{Hash: HashBytes(data)}
		switch {
		case had && !newRoom && old.Hash == f.Hash:
			f = old
		case newRoom && next.Commit != "" && !edits[path] && d.onDisk(path, f.Hash):
			f.Commit = next.Commit // git keeps this version for us
			changed = true
		default:
			if err := s.writeObject(f.Hash, data); err != nil {
				d.setError("cannot save the sync state: %v", err)
				return
			}
			changed, objects = true, true
		}
		next.Files[path] = f
	}
	if !changed {
		return
	}
	data, err := json.Marshal(next)
	if err == nil {
		err = writePrivate(filepath.Join(s.dir, "state.json"), data)
	}
	if err != nil {
		d.setError("cannot save the sync state: %v", err)
		return
	}
	s.last, s.seen = next, baselines
	if objects {
		s.collectGarbage()
	}
}

func (d *Daemon) onDisk(path, hash string) bool {
	data, _, ok := d.readFile(path)
	return ok && HashBytes(data) == hash
}

func sameConflicts(a, b []protocol.ShadowConflict) bool {
	if len(a) != len(b) {
		return false
	}
	known := make(map[string]string)
	for _, c := range a {
		known[c.FilePath] = c.RemoteHash
	}
	for _, c := range b {
		if known[c.FilePath] != c.RemoteHash {
			return false
		}
	}
	return true
}

func (s *stateStore) writeObject(hash string, data []byte) error {
	if _, err := os.Stat(s.object(hash)); err == nil {
		return nil
	}
	return writePrivate(s.object(hash), data)
}

// collectGarbage removes objects no file refers to any more.
func (s *stateStore) collectGarbage() {
	used := make(map[string]bool)
	for _, f := range s.last.Files {
		used[f.Hash] = true
	}
	entries, _ := os.ReadDir(filepath.Join(s.dir, "objects"))
	for _, e := range entries {
		if !used[e.Name()] {
			_ = os.Remove(s.object(e.Name()))
		}
	}
}

// writePrivate replaces a file in one step, so that a crash leaves the old or the new one.
func writePrivate(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// restoreState continues where the previous run stopped. It is called once at startup, when
// the baselines are the files as they are now; files edited since then get their earlier
// baseline back, which makes them differ from it and be sent.
func (d *Daemon) restoreState() {
	st, ok := d.state.load()
	if !ok || st.Room != d.cfg.WorkspaceID {
		return
	}
	repo := d.repo()
	var edits map[string]bool
	moved := false
	if repo != nil {
		edits = repo.localEdits()
		moved = repo.commit != st.Commit
	}
	// Files that git changed while we were stopped reach teammates through git.
	byGit := func(path string) bool { return moved && !edits[path] }

	d.syncMu.Lock()
	defer d.syncMu.Unlock()
	changed := 0
	now := d.shadow.snapshots()
	for path, data := range now {
		f, had := st.Files[path]
		if byGit(path) || (had && f.Hash == HashBytes(data)) || (!had && repo != nil && !edits[path]) {
			continue
		}
		changed++
		if base, ok := d.state.content(repo, path, f); had && ok {
			d.shadow.RecordSnapshot(path, base)
		} else {
			d.shadow.DropSnapshot(path) // new, or as good as new
		}
	}
	for path, f := range st.Files {
		if _, exists := now[path]; exists || byGit(path) || neverSync(path) {
			continue
		}
		if _, err := os.Lstat(d.abs(path)); !os.IsNotExist(err) {
			continue // still there, but no longer synced
		}
		if base, ok := d.state.content(repo, path, f); ok {
			changed++
			d.shadow.RecordSnapshot(path, base)
		}
	}
	d.shadow.restoreConflicts(st.Conflicts)
	if !moved {
		// After a pull the files may be newer than the room's history; then the history is
		// treated with the same care as on a first visit.
		d.mu.Lock()
		d.epoch, d.lastSeq, d.offlineSince = st.Epoch, st.LastSeq, st.SavedAt
		d.mu.Unlock()
	}
	if changed > 0 {
		d.logger.Printf("[daemon] %d file(s) changed while the daemon was stopped; sending them", changed)
	}
}
