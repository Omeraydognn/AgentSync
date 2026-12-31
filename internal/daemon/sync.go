package daemon

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/fsnotify/fsnotify"

	"github.com/Omeraydognn/AgentSync/internal/ast"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	headPollInterval = 2 * time.Second
	// rescanInterval is the safety net for file events the operating system dropped.
	rescanInterval = 30 * time.Second
	// maxInFlight limits changes waiting for the server's acknowledgement.
	maxInFlight = 64
	// maxPayloadBytes keeps a change below the server's 4 MiB message limit.
	maxPayloadBytes = 3800 << 10
)

// ---- noticing changes ----

// fileWatcher queues events without limit. On Windows, fsnotify's Add waits for the goroutine
// that also delivers events, so somebody must keep receiving them while folders are added.
type fileWatcher struct {
	*fsnotify.Watcher
	queued chan fsnotify.Event
}

func (d *Daemon) startWatcher() (*fileWatcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &fileWatcher{Watcher: fw, queued: make(chan fsnotify.Event)}
	go d.queueEvents(w)
	d.watchTree(w, d.cfg.WorkspaceRoot, false)
	return w, nil
}

// queueEvents runs until the watcher is closed.
func (d *Daemon) queueEvents(w *fileWatcher) {
	var queue []fsnotify.Event
	for {
		var out chan fsnotify.Event // nil, and thus never ready, while the queue is empty
		var next fsnotify.Event
		if len(queue) > 0 {
			out, next = w.queued, queue[0]
		}
		select {
		case event, ok := <-w.Events:
			if !ok {
				return
			}
			queue = append(queue, event)
		case err, ok := <-w.Errors:
			if !ok {
				return
			}
			// Most likely an event queue overflow: some changes were not reported.
			d.logger.Printf("[daemon] watcher error, rescanning: %v", err)
			d.requestRescan()
		case out <- next:
			queue = queue[1:]
		}
	}
}

// watchTree watches dir and everything below it that is not ignored. With report set, files
// already there are treated as changed: they were created before the watch existed.
func (d *Daemon) watchTree(w *fileWatcher, dir string, report bool) {
	root := d.cfg.WorkspaceRoot
	seen := make(map[string]bool)
	failed := false
	for {
		var dirs, files []string
		_ = filepath.WalkDir(dir, func(p string, entry fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, relErr := filepath.Rel(root, p)
			if relErr != nil {
				return nil
			}
			rel = filepath.ToSlash(rel)
			if !entry.IsDir() {
				files = append(files, rel)
				return nil
			}
			if p != root && shouldIgnoreDir(entry.Name()) {
				return filepath.SkipDir
			}
			if !seen[rel] {
				seen[rel] = true
				dirs = append(dirs, rel)
			}
			return nil
		})
		// Something may have been created in a folder after it was listed and before it was
		// watched. So look again until there is no folder that was not watched already.
		if len(dirs) == 0 {
			if report {
				for _, f := range files {
					d.markDirty(f)
				}
			}
			return
		}
		ignored := d.repo().ignored(dirs)
		for _, rel := range dirs {
			if ignored[rel] {
				continue
			}
			if err := w.Add(filepath.Join(root, filepath.FromSlash(rel))); err != nil && !failed {
				failed = true
				d.setError("cannot watch %s: %v (changes there are noticed only every %s; on Linux raise fs.inotify.max_user_watches)", rel, err, rescanInterval)
			}
		}
	}
}

func (d *Daemon) watchLoop(ctx context.Context, w *fileWatcher) {
	for {
		select {
		case <-ctx.Done():
			return
		case event := <-w.queued:
			d.handleEvent(w, event)
		}
	}
}

func (d *Daemon) handleEvent(w *fileWatcher, event fsnotify.Event) {
	if event.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Remove|fsnotify.Rename) == 0 {
		return
	}
	rel, err := filepath.Rel(d.cfg.WorkspaceRoot, event.Name)
	if err != nil {
		return
	}
	norm := protocol.NormalizeFilePath(rel)
	if event.Has(fsnotify.Create) {
		if info, err := os.Lstat(event.Name); err == nil && info.IsDir() {
			if !neverSync(norm + "/x") {
				d.watchTree(w, event.Name, true)
			}
			return
		}
	}
	if event.Op&(fsnotify.Remove|fsnotify.Rename) != 0 {
		// A directory that was moved away takes its files with it without further events.
		prefix := norm + "/"
		for _, p := range d.shadow.SnapshotPaths() {
			if strings.HasPrefix(p, prefix) {
				d.markDirty(p)
			}
		}
	}
	d.markDirty(norm)
}

func (d *Daemon) markDirty(norm string) {
	if norm == "" || neverSync(norm) {
		return
	}
	d.dirtyMu.Lock()
	d.dirty[norm] = struct{}{}
	d.lastDirty = time.Now()
	d.dirtyMu.Unlock()
	d.wakeWorker()
}

func (d *Daemon) requestRescan() {
	d.dirtyMu.Lock()
	d.rescanAll = true
	d.dirtyMu.Unlock()
	d.wakeWorker()
}

func (d *Daemon) wakeWorker() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// ---- the sync worker ----

type fileStamp struct {
	size  int64
	mtime time.Time
}

// syncLoop is the only place that turns file changes into messages.
func (d *Daemon) syncLoop(ctx context.Context) {
	poll := time.NewTicker(headPollInterval)
	defer poll.Stop()
	lastScan, lastSave := time.Now(), time.Time{}
	stamps := make(map[string]fileStamp)
	for {
		select {
		case <-ctx.Done():
			d.flush(context.Background(), stamps)
			return
		case <-d.wake:
			d.debounce(ctx)
		case <-poll.C:
			d.expireLocks()
			if time.Since(lastScan) >= rescanInterval {
				lastScan = time.Now()
				d.scanForChanges(stamps, false)
			}
		}
		again := !d.flush(ctx, stamps)
		if time.Since(lastSave) >= headPollInterval {
			lastSave = time.Now()
			d.saveState()
		}
		if again {
			select {
			case <-ctx.Done():
			case <-time.After(100 * time.Millisecond):
				d.wakeWorker()
			}
		}
	}
}

// debounce waits until files have been quiet for a moment, but not longer than a second.
func (d *Daemon) debounce(ctx context.Context) {
	for start := time.Now(); time.Since(start) < time.Second; {
		d.dirtyMu.Lock()
		wait := d.cfg.DebounceDuration - time.Since(d.lastDirty)
		d.dirtyMu.Unlock()
		if wait <= 0 {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

// scanForChanges marks files whose size or modification time changed since the last scan, or
// all files.
func (d *Daemon) scanForChanges(stamps map[string]fileStamp, all bool) {
	present := make(map[string]bool)
	for _, p := range syncableFiles(d.cfg.WorkspaceRoot, d.repo()) {
		info, err := os.Lstat(d.abs(p))
		if err != nil {
			continue
		}
		present[p] = true
		stamp := fileStamp{info.Size(), info.ModTime()}
		if all || stamps[p] != stamp {
			stamps[p] = stamp
			d.markDirty(p)
		}
	}
	for p := range stamps {
		if !present[p] {
			delete(stamps, p)
		}
	}
	for _, p := range d.shadow.SnapshotPaths() {
		if !present[p] {
			d.markDirty(p)
		}
	}
}

// flush sends every pending change. It returns false if it has to be called again soon.
func (d *Daemon) flush(ctx context.Context, stamps map[string]fileStamp) bool {
	if d.repo() == nil {
		// `git init` may be run while we are running, and .gitignore counts from then on.
		if info, err := os.Lstat(d.abs(".git")); err == nil {
			if r := openGitRepo(d.cfg.WorkspaceRoot); r != nil {
				d.gitRepo.Store(r)
				d.followGit(true)
			} else if time.Since(info.ModTime()) < 5*time.Second {
				return false // still being created
			}
		}
	}
	if d.repo() != nil {
		if d.repo().busy() {
			return false
		}
		if branchChanged, rewritten := d.repo().refresh(); branchChanged || rewritten {
			d.followGit(branchChanged)
		}
	}
	if d.cfg.ServerURL != "" && !d.isServerConnected() {
		return true // everything is compared again after connecting
	}

	d.dirtyMu.Lock()
	rescan := d.rescanAll
	d.rescanAll = false
	d.dirtyMu.Unlock()
	if rescan {
		d.scanForChanges(stamps, true)
	}
	d.dirtyMu.Lock()
	paths := make([]string, 0, len(d.dirty))
	for p := range d.dirty {
		paths = append(paths, p)
	}
	clear(d.dirty)
	d.dirtyMu.Unlock()
	if len(paths) == 0 {
		return true
	}

	sort.Strings(paths)
	ignored := d.repo().ignored(paths)
	for i, p := range paths {
		if ignored[p] {
			continue
		}
		for d.inFlight() >= maxInFlight && d.isServerConnected() && ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
		}
		if d.cfg.ServerURL != "" && !d.isServerConnected() {
			for _, rest := range paths[i:] {
				d.markDirty(rest)
			}
			return true
		}
		d.syncMu.Lock()
		// While an agent holds a lock on the file, teammates get the edit in one piece when
		// it is released.
		if !d.ownsLockOnFile(p) {
			if patch, changed := d.preparePatch(p); changed {
				d.publish(patch)
			}
		}
		d.syncMu.Unlock()
	}
	return true
}

// followGit handles a checkout, pull, merge, rebase or reset. Files that now match HEAD were
// changed by git, not by an edit: teammates get them through git too, so they become the new
// baseline instead of being sent.
func (d *Daemon) followGit(branchChanged bool) {
	d.logger.Printf("[daemon] git moved HEAD to %s (%.12s)", d.repo().branch, d.repo().commit)
	d.mu.Lock()
	d.gitBranchName = d.repo().branch
	d.gitHead = d.repo().headFile()
	d.warning = ""
	newWS := protocol.ScopedWorkspaceID(d.baseWS, d.repo().branch, d.cfg.BranchScope)
	roomChanged := newWS != d.cfg.WorkspaceID
	d.mu.Unlock()

	if roomChanged {
		// Leave the old branch's room first, so nothing from the new branch gets into it.
		d.closeWS()
		d.syncMu.Lock()
		d.outMu.Lock()
		d.outbox = nil
		d.outMu.Unlock()
		d.mu.Lock()
		d.cfg.WorkspaceID = newWS
		d.epoch, d.lastSeq = "", 0
		clear(d.localLocks)
		d.recentPatches = nil
		d.mu.Unlock()
		d.syncMu.Unlock()
		d.dirtyMu.Lock()
		clear(d.dirty)
		d.dirtyMu.Unlock()
		d.resetBaselines()
		d.closeWS() // in case the connector was quick enough to rejoin the old room
		return
	}

	edits := d.repo().localEdits()
	d.syncMu.Lock()
	defer d.syncMu.Unlock()
	known := make(map[string]bool)
	for _, p := range syncableFiles(d.cfg.WorkspaceRoot, d.repo()) {
		known[p] = true
		if edits[p] {
			d.markDirty(p)
		} else if data, _, ok := d.readFile(p); ok {
			d.shadow.RecordSnapshot(p, data)
		}
	}
	for _, p := range d.shadow.SnapshotPaths() {
		if !known[p] {
			if edits[p] {
				d.markDirty(p)
			} else {
				d.shadow.DropSnapshot(p)
			}
		}
	}
}

// resetBaselines declares the current state of the workspace as known to everybody.
func (d *Daemon) resetBaselines() {
	d.syncMu.Lock()
	defer d.syncMu.Unlock()
	d.shadow.Reset()
	for _, p := range syncableFiles(d.cfg.WorkspaceRoot, d.repo()) {
		if data, _, ok := d.readFile(p); ok {
			d.shadow.RecordSnapshot(p, data)
		}
	}
}

func (d *Daemon) abs(norm string) string {
	return filepath.Join(d.cfg.WorkspaceRoot, filepath.FromSlash(norm))
}

// readFile reads a regular file that is small enough to sync. Symbolic links are not followed:
// they may point outside the workspace. Text is returned with LF line endings.
func (d *Daemon) readFile(norm string) ([]byte, fileInfo, bool) {
	abs, err := resolveInside(d.cfg.WorkspaceRoot, norm)
	if err != nil {
		return nil, fileInfo{}, false
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return nil, fileInfo{}, false
	}
	if info.Size() > maxSyncFileBytes {
		if _, seen := d.skipped.LoadOrStore(norm, true); !seen {
			d.logger.Printf("[daemon] not syncing %s: %d bytes is over the %d byte limit", norm, info.Size(), maxSyncFileBytes)
		}
		return nil, fileInfo{}, false
	}
	data, err := os.ReadFile(abs)
	crlf, _ := usesCRLF(data)
	return toLF(data), fileInfo{executable: info.Mode()&0o100 != 0, crlf: crlf}, err == nil
}

// fileInfo is what teammates need to know about a file besides its content.
type fileInfo struct{ executable, crlf bool }

// preparePatch compares a file with its baseline. If they differ it advances the baseline and
// returns the change, ready to be published. The caller holds syncMu.
func (d *Daemon) preparePatch(norm string) (protocol.PatchRecord, bool) {
	base, hasBase := d.shadow.GetSnapshot(norm)
	patch := protocol.PatchRecord{
		ID:          "p-" + newReqID() + newReqID(),
		WorkspaceID: d.workspaceID(),
		FilePath:    norm,
		SymbolName:  "*",
		OwnerNodeID: d.nodeID,
		Developer:   d.cfg.Developer,
		Agent:       d.cfg.Agent,
		Timestamp:   time.Now().UTC(),
	}
	if hasBase {
		patch.BaseHash = HashBytes(base)
	}

	if _, err := os.Lstat(d.abs(norm)); os.IsNotExist(err) {
		if !hasBase {
			return patch, false
		}
		patch.Summary = "deleted " + norm
		if !d.seal(&patch, protocol.SecretPatchBundle{Deleted: true}) {
			return patch, false
		}
		d.shadow.DropSnapshot(norm)
		return patch, true
	}

	data, info, ok := d.readFile(norm)
	if !ok {
		return patch, false
	}
	patch.ContentHash = HashBytes(data)
	if hasBase && patch.ContentHash == patch.BaseHash {
		return patch, false
	}

	bundle := protocol.SecretPatchBundle{Executable: info.executable, CRLF: info.crlf}
	if utf8.Valid(data) && utf8.Valid(base) {
		bundle.Content = string(data)
		if hasBase {
			text := string(base)
			bundle.Base = &text
		}
		bundle.UnifiedDiff = GenerateUnifiedDiff(norm, string(base), string(data))
		bundle.SymbolPatches, _ = ast.BuildSymbolPatches(norm, base, data)
	} else {
		bundle.Binary = data
	}
	if n := len(bundle.SymbolPatches); n > 0 {
		var names []string
		for _, sp := range bundle.SymbolPatches[:min(n, 10)] {
			names = append(names, sp.SymbolName)
		}
		patch.SymbolName = strings.Join(names, ",")
	}
	patch.Summary = "local edit on " + norm + "::" + patch.SymbolName

	if !d.seal(&patch, bundle) {
		// Without the previous version teammates can still take the change if they have it.
		bundle.Base, bundle.UnifiedDiff, bundle.SymbolPatches = nil, "", nil
		if !d.seal(&patch, bundle) {
			d.setError("cannot send %s: the change is too large", norm)
			return patch, false
		}
	}
	d.shadow.RecordSnapshot(norm, data)
	return patch, true
}

// seal puts the code into patch: encrypted, in plaintext if the user asked for that, or not
// at all. It returns false if the result is too large to send.
func (d *Daemon) seal(patch *protocol.PatchRecord, bundle protocol.SecretPatchBundle) bool {
	switch {
	case len(d.e2eeKey) == 32:
		enc, err := protocol.EncryptPatchBundle(d.e2eeKey, bundle, protocol.PatchAAD(*patch))
		if err != nil {
			d.setError("encrypt %s: %v", patch.FilePath, err)
			return false
		}
		patch.EncryptedPayload = enc
		return len(enc) <= maxPayloadBytes
	case d.cfg.SyncCode:
		patch.Bundle = &bundle
		size := len(bundle.Content) + len(bundle.Binary)*4/3 + len(bundle.UnifiedDiff)
		if bundle.Base != nil {
			size += len(*bundle.Base)
		}
		for _, sp := range bundle.SymbolPatches {
			size += len(sp.NewSource)
		}
		return size <= maxPayloadBytes*3/4 // leave room for JSON escaping
	}
	return true
}

// openBundle returns the code carried by patch, or nil if there is none for us. When a key is
// configured only authenticated content counts; plaintext could come from anybody.
func (d *Daemon) openBundle(patch protocol.PatchRecord) (*protocol.SecretPatchBundle, error) {
	if len(d.e2eeKey) == 32 {
		if patch.EncryptedPayload == "" {
			return nil, nil
		}
		b, err := protocol.DecryptPatchBundle(d.e2eeKey, patch.EncryptedPayload, protocol.PatchAAD(patch))
		if err != nil {
			return nil, err
		}
		return &b, nil
	}
	if d.cfg.SyncCode {
		return patch.Bundle, nil
	}
	return nil, nil
}

// ---- applying teammates' changes ----

// leftBranch reports that git has switched branches since the current room was joined, so the
// room's changes no longer belong in the working tree.
func (d *Daemon) leftBranch() bool {
	if d.repo() == nil || !d.cfg.BranchScope {
		return false
	}
	d.repo().waitForCheckout()
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.repo().headFile() != d.gitHead
}

func (d *Daemon) applyRemote(patch protocol.PatchRecord) {
	if patch.OwnerNodeID == d.nodeID {
		return
	}
	norm, err := protocol.SafeRelativePath(patch.FilePath)
	if err != nil || neverSync(norm) {
		d.logger.Printf("[daemon] refused remote change to %q", patch.FilePath)
		return
	}
	bundle, err := d.openBundle(patch)
	if err != nil {
		d.setError("cannot read a change to %s from %s: %v", patch.FilePath, patch.Developer, err)
		return
	}
	meta := patch.WithoutCode()
	if bundle != nil {
		meta.UnifiedDiff = bundle.UnifiedDiff
		meta.Lines = countLines(bundle, patch.BaseHash)
	}
	d.mu.Lock()
	d.appendPatchLocked(meta)
	d.mu.Unlock()
	if bundle == nil {
		return
	}
	patch.Bundle = bundle

	d.syncMu.Lock()
	applied, merged, conflict, err := d.shadow.ApplyRemotePatch(patch)
	d.syncMu.Unlock()
	switch {
	case err != nil:
		d.setError("failed applying remote patch %s: %v", patch.FilePath, err)
	case conflict != nil:
		d.logger.Printf("[daemon] CONFLICT on %s with %s (%s): your file is untouched, theirs is in %s",
			conflict.FilePath, conflict.RemoteDeveloper, conflict.RemoteAgent, conflict.ShadowPath)
	case merged:
		d.logger.Printf("[daemon] merged %s from %s (%s) with local edits", patch.FilePath, patch.Developer, patch.Agent)
	case applied:
		d.logger.Printf("[daemon] applied %s from %s (%s)", patch.FilePath, patch.Developer, patch.Agent)
	}
	// Local edits that were merged but not sent yet, or that won over a deletion.
	d.markDirty(norm)
}

// applyReplay applies the changes missed while disconnected, oldest first.
//
// For each file it looks for the point in the history the local version corresponds to and
// continues from there. A fresh node, which has never been in the room, skips files that match
// no point: they may well be newer than the whole history, because git moved on, and merging
// old changes into them would bring back what somebody has since removed.
func (d *Daemon) applyReplay(patches []protocol.PatchRecord, fresh bool) {
	start := make(map[string]int) // file -> index of the first change to apply
	local := make(map[string]string)
	var created []string
	for i, p := range patches {
		norm, err := protocol.SafeRelativePath(p.FilePath)
		if err != nil || p.OwnerNodeID == d.nodeID || (p.EncryptedPayload == "" && p.Bundle == nil) {
			continue
		}
		hash, seen := local[norm]
		if !seen {
			if data, _, ok := d.readFile(norm); ok {
				hash = HashBytes(data)
			} else if _, err := os.Lstat(d.abs(norm)); err == nil {
				hash = "unreadable"
			}
			local[norm] = hash
		}
		switch hash {
		case p.ContentHash: // empty for a deletion, like the hash of a missing file
			start[norm] = i + 1
		case p.BaseHash:
			start[norm] = i
			if hash == "" {
				created = append(created, norm)
			}
		}
	}
	if fresh {
		// Missing here, created in the room, but known to git: it was committed and has been
		// deleted since.
		for p := range d.repo().everCommitted(created) {
			delete(start, p)
		}
	}

	skipped := make(map[string]bool)
	for i, p := range patches {
		norm, _ := protocol.SafeRelativePath(p.FilePath)
		first, known := start[norm]
		_, hasCode := local[norm]
		switch {
		case known && i < first:
		case fresh && hasCode && !known:
			skipped[norm] = true
		default:
			d.applyRemote(p)
		}
	}
	if len(skipped) > 0 {
		names := make([]string, 0, len(skipped))
		for n := range skipped {
			names = append(names, n)
		}
		sort.Strings(names)
		d.logger.Printf("[daemon] not applying earlier changes to %d file(s) whose local version is unrelated to them: %s",
			len(names), strings.Join(names[:min(len(names), 20)], ", "))
	}
}
