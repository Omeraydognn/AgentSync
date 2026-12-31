package daemon

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/Omeraydognn/AgentSync/internal/ast"
	"github.com/Omeraydognn/AgentSync/internal/merge"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// HashBytes computes the hex-encoded SHA-256 hash of data.
func HashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ShadowPatcher applies incoming remote patches safely.
//
// For every file it remembers a baseline: the version teammates are known to have. A file
// whose disk content equals its baseline has nothing to send, which is also what keeps a
// remote change that was just written to disk from being echoed back.
//
// An incoming patch says which version it was made from (BaseHash). In order:
//  1. The local file is that version, or does not exist: take the remote version.
//  2. The local file has other changes: three-way merge.
//  3. Both sides changed the same lines: keep the local file untouched, store the remote
//     version in .agentsync/shadows/ and report a ShadowConflict.
type ShadowPatcher struct {
	mu            sync.RWMutex
	workspaceRoot string
	shadowDir     string
	baseSnapshots map[string][]byte
	conflicts     map[string]protocol.ShadowConflict // keyed by normalized filePath
	mergeCount    atomic.Int64
}

// NewShadowPatcher creates a ShadowPatcher rooted at workspaceRoot.
func NewShadowPatcher(workspaceRoot string) *ShadowPatcher {
	return &ShadowPatcher{
		workspaceRoot: workspaceRoot,
		shadowDir:     filepath.Join(workspaceRoot, ".agentsync", "shadows"),
		baseSnapshots: make(map[string][]byte),
		conflicts:     make(map[string]protocol.ShadowConflict),
	}
}

// ASTMergeCount returns the number of clean merges of concurrent edits performed.
func (sp *ShadowPatcher) ASTMergeCount() int64 { return sp.mergeCount.Load() }

// RecordSnapshot sets the baseline for filePath. content must not be modified afterwards.
func (sp *ShadowPatcher) RecordSnapshot(filePath string, content []byte) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.baseSnapshots[protocol.NormalizeFilePath(filePath)] = content
}

// DropSnapshot forgets the baseline for filePath: teammates do not have the file.
func (sp *ShadowPatcher) DropSnapshot(filePath string) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	delete(sp.baseSnapshots, protocol.NormalizeFilePath(filePath))
}

// GetSnapshot returns the baseline for filePath, if any. The caller must not modify it.
func (sp *ShadowPatcher) GetSnapshot(filePath string) ([]byte, bool) {
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	b, ok := sp.baseSnapshots[protocol.NormalizeFilePath(filePath)]
	return b, ok
}

// SnapshotPaths returns every path that has a baseline.
func (sp *ShadowPatcher) SnapshotPaths() []string {
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	out := make([]string, 0, len(sp.baseSnapshots))
	for p := range sp.baseSnapshots {
		out = append(out, p)
	}
	return out
}

// snapshots returns a copy of all baselines. The contents must not be modified.
func (sp *ShadowPatcher) snapshots() map[string][]byte {
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	return maps.Clone(sp.baseSnapshots)
}

// restoreConflicts brings back the conflicts of an earlier run that are still unresolved.
func (sp *ShadowPatcher) restoreConflicts(conflicts []protocol.ShadowConflict) {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	for _, c := range conflicts {
		if _, err := os.Stat(c.ShadowPath); err == nil && filepath.Dir(c.ShadowPath) == sp.shadowDir {
			sp.conflicts[c.FilePath] = c
		}
	}
}

// Reset forgets all baselines and conflicts.
func (sp *ShadowPatcher) Reset() {
	sp.mu.Lock()
	defer sp.mu.Unlock()
	clear(sp.baseSnapshots)
	clear(sp.conflicts)
}

var errFileChanged = errors.New("file changed while it was being updated")

// ApplyRemotePatch applies a remote patch to disk; see ShadowPatcher for the rules. merged
// reports that remote changes were combined with local ones.
func (sp *ShadowPatcher) ApplyRemotePatch(patch protocol.PatchRecord) (applied bool, merged bool, conflict *protocol.ShadowConflict, err error) {
	bundle := patch.Bundle
	if bundle == nil {
		if !patch.Deleted && patch.Content == "" {
			return false, false, nil, nil // metadata only
		}
		bundle = &protocol.SecretPatchBundle{
			Content: patch.Content, UnifiedDiff: patch.UnifiedDiff,
			SymbolPatches: patch.SymbolPatches, Deleted: patch.Deleted,
		}
	}
	norm, err := protocol.SafeRelativePath(patch.FilePath)
	if err != nil {
		return false, false, nil, err
	}
	absPath, err := resolveInside(sp.workspaceRoot, norm)
	if err != nil {
		return false, false, nil, err
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()
	// Somebody may save the file between our read and our write; start over if so.
	for attempt := 0; attempt < 5; attempt++ {
		if bundle.Deleted {
			applied, err = sp.applyDelete(norm, absPath, patch)
		} else {
			applied, merged, conflict, err = sp.applyContent(norm, absPath, patch, bundle)
		}
		if !errors.Is(err, errFileChanged) {
			break
		}
	}
	return applied, merged, conflict, err
}

func (sp *ShadowPatcher) applyContent(norm, absPath string, patch protocol.PatchRecord, bundle *protocol.SecretPatchBundle) (bool, bool, *protocol.ShadowConflict, error) {
	remote := bundle.Bytes()
	if patch.ContentHash != "" && patch.ContentHash != HashBytes(remote) {
		return false, false, nil, fmt.Errorf("content of %s does not match its hash", norm)
	}
	remote = toLF(remote)
	remoteHash := HashBytes(remote)

	onDisk, err := os.ReadFile(absPath)
	exists := err == nil
	if err != nil && !os.IsNotExist(err) {
		return false, false, nil, err
	}
	local, localHash, crlf := toLF(onDisk), "", bundle.CRLF
	if exists {
		localHash = HashBytes(local)
		if c, known := usesCRLF(onDisk); known {
			crlf = c
		}
	}

	result, newBase, wasMerged := remote, remote, false
	if exists && localHash != remoteHash && localHash != patch.BaseHash {
		var base []byte
		if bundle.Base != nil {
			base = toLF([]byte(*bundle.Base))
		}
		merged, ok := mergeFile(norm, base, local, remote, bundle.SymbolPatches)
		if !ok {
			c, err := sp.divert(norm, patch, bundle, local, remote, remoteHash, localHash, crlf)
			return false, false, c, err
		}
		merged = toLF(merged)
		result, newBase, wasMerged = merged, merged, true
		// Local edits that have not been sent yet stay out of the baseline, so that they are
		// still recognised as edits and sent later.
		if prev, ok := sp.baseSnapshots[norm]; ok && !bytes.Equal(prev, local) {
			if b, ok := mergeFile(norm, base, prev, remote, bundle.SymbolPatches); ok {
				newBase = toLF(b)
			} else {
				newBase = remote
			}
		}
	}

	if !exists || !bytes.Equal(result, local) {
		mode := fs.FileMode(0o644)
		if bundle.Executable {
			mode = 0o755
		}
		if err := writeFileAtomic(absPath, withEOL(result, crlf), mode, exists, HashBytes(onDisk)); err != nil {
			return false, false, nil, err
		}
	}
	sp.baseSnapshots[norm] = newBase
	sp.clearConflict(norm)
	if wasMerged {
		sp.mergeCount.Add(1)
	}
	return true, wasMerged, nil, nil
}

// divert stores a conflicting remote version next to the workspace without touching the file.
// The copy gets the line endings of the local file, so that comparing the two shows only the
// real differences.
func (sp *ShadowPatcher) divert(norm string, patch protocol.PatchRecord, bundle *protocol.SecretPatchBundle, local, remote []byte, remoteHash, localHash string, crlf bool) (*protocol.ShadowConflict, error) {
	if err := os.MkdirAll(sp.shadowDir, 0o700); err != nil {
		return nil, fmt.Errorf("create shadow dir: %w", err)
	}
	pathHash := sha256.Sum256([]byte(norm))
	name := strings.ReplaceAll(norm, "/", "__")
	if len(name) > 150 {
		name = name[len(name)-150:]
	}
	shadowPath := filepath.Join(sp.shadowDir, fmt.Sprintf("%s.%x.shadow", name, pathHash[:4]))
	if err := os.WriteFile(shadowPath, withEOL(remote, crlf), 0o600); err != nil {
		return nil, fmt.Errorf("write shadow buffer: %w", err)
	}
	diff := bundle.UnifiedDiff
	if diff == "" && utf8.Valid(local) && utf8.Valid(remote) {
		diff = GenerateUnifiedDiff(norm, string(local), string(remote))
	}
	c := protocol.ShadowConflict{
		FilePath:        norm,
		SymbolName:      patch.SymbolName,
		RemoteDeveloper: patch.Developer,
		RemoteAgent:     patch.Agent,
		RemoteSummary:   patch.Summary,
		RemoteHash:      remoteHash,
		LocalHash:       localHash,
		ShadowPath:      shadowPath,
		UnifiedDiff:     diff,
		DetectedAt:      time.Now().UTC(),
	}
	sp.conflicts[norm] = c
	return &c, nil
}

func (sp *ShadowPatcher) clearConflict(norm string) {
	if c, ok := sp.conflicts[norm]; ok {
		_ = os.Remove(c.ShadowPath)
		delete(sp.conflicts, norm)
	}
}

func (sp *ShadowPatcher) applyDelete(norm, absPath string, patch protocol.PatchRecord) (bool, error) {
	local, err := os.ReadFile(absPath)
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if err == nil {
		if patch.BaseHash != "" && HashBytes(toLF(local)) != patch.BaseHash {
			// An edit beats a concurrent deletion. Without a baseline the file counts as new,
			// so if this edit is not on its way yet, it will be.
			delete(sp.baseSnapshots, norm)
			return false, nil
		}
		if err := sp.backup(norm, local); err != nil {
			return false, err
		}
		if err := os.Remove(absPath); err != nil && !os.IsNotExist(err) {
			return false, err
		}
	}
	delete(sp.baseSnapshots, norm)
	sp.clearConflict(norm)
	return true, nil
}

// backup keeps a copy of a file that is about to disappear in .agentsync/trash/. Even an
// unmodified file may never have been committed anywhere.
func (sp *ShadowPatcher) backup(norm string, content []byte) error {
	dir := filepath.Join(sp.workspaceRoot, ".agentsync", "trash")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	flat := strings.ReplaceAll(norm, "/", "__")
	if len(flat) > 200 {
		flat = flat[len(flat)-200:]
	}
	name := filepath.Join(dir, flat)
	for i := 0; ; i++ {
		target := name + ".bak"
		if i > 0 {
			target = fmt.Sprintf("%s.%d.bak", name, i)
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		_, err = f.Write(content)
		return errors.Join(err, f.Close())
	}
}

// mergeFile combines two versions of a file that share base. The outcome does not depend on
// which version is local, so all machines arrive at the same file.
func mergeFile(path string, base, local, remote []byte, symbolPatches []protocol.SymbolPatch) ([]byte, bool) {
	if !utf8.Valid(base) || !utf8.Valid(local) || !utf8.Valid(remote) {
		return nil, false
	}
	if out, ok := merge.ThreeWay(base, local, remote, false); ok {
		return out, true
	}
	if _, supported := ast.ForFile(path); !supported || len(base) == 0 {
		return nil, false
	}
	// Two agents each adding a function at the same spot: keep both, provided the result
	// parses and every symbol in it is exactly one side's version.
	if out, ok := merge.ThreeWay(base, local, remote, true); ok && isSymbolUnion(path, out, local, remote) {
		return out, true
	}
	// Edits to neighbouring symbols: replace whole symbols, but only if the symbol patches
	// describe the remote change completely (no lost imports, comments or deletions).
	for _, p := range symbolPatches {
		if p.OldHash == "" {
			return nil, false
		}
	}
	if full, ok, _ := ast.ApplySymbolPatches(path, base, symbolPatches); !ok || !bytes.Equal(full, remote) {
		return nil, false
	}
	out, ok, _ := ast.ApplySymbolPatches(path, local, symbolPatches)
	return out, ok
}

func isSymbolUnion(path string, merged, a, b []byte) bool {
	if !ast.ParsesCleanly(path, merged) {
		return false
	}
	known := make(map[string]bool)
	for _, src := range [][]byte{a, b} {
		syms, err := ast.ExtractSymbols(path, src)
		if err != nil {
			return false
		}
		for _, s := range syms {
			known[s.Kind+":"+s.Name+":"+s.Hash] = true
		}
	}
	syms, err := ast.ExtractSymbols(path, merged)
	if err != nil {
		return false
	}
	seen := make(map[string]bool)
	for _, s := range syms {
		key := s.Kind + ":" + s.Name
		if seen[key] || !known[key+":"+s.Hash] {
			return false
		}
		seen[key] = true
	}
	return len(syms) > 0
}

// ResolveConflict resolves an active shadow conflict using keep_local, accept_remote, or
// mark_merged. After keep_local or mark_merged the file differs from its baseline, so the
// daemon sends the chosen version to teammates.
func (sp *ShadowPatcher) ResolveConflict(filePath, strategy string) (protocol.ResolveConflictResponse, error) {
	norm, err := protocol.SafeRelativePath(filePath)
	if err != nil {
		return protocol.ResolveConflictResponse{}, err
	}
	absPath, err := resolveInside(sp.workspaceRoot, norm)
	if err != nil {
		return protocol.ResolveConflictResponse{}, err
	}
	strategy = strings.ToLower(strings.TrimSpace(strategy))

	sp.mu.Lock()
	defer sp.mu.Unlock()

	conflict, ok := sp.conflicts[norm]
	if !ok {
		return protocol.ResolveConflictResponse{
			FilePath: norm,
			Strategy: strategy,
			Message:  fmt.Sprintf("no active shadow conflict for %s", norm),
		}, nil
	}
	if strategy != "accept_remote" && strategy != "keep_local" && strategy != "mark_merged" {
		return protocol.ResolveConflictResponse{}, fmt.Errorf("invalid strategy %q (must be keep_local, accept_remote, or mark_merged)", strategy)
	}
	remote, err := os.ReadFile(conflict.ShadowPath)
	if err != nil {
		return protocol.ResolveConflictResponse{}, fmt.Errorf("read shadow file: %w", err)
	}

	message := fmt.Sprintf("kept the local version of %s; it will be sent to teammates", norm)
	if strategy == "accept_remote" {
		local, readErr := os.ReadFile(absPath)
		localHash := ""
		if readErr == nil {
			localHash = HashBytes(local)
			if err := sp.backup(norm, local); err != nil {
				return protocol.ResolveConflictResponse{}, err
			}
		}
		if err := writeFileAtomic(absPath, remote, 0o644, readErr == nil, localHash); err != nil {
			return protocol.ResolveConflictResponse{}, err
		}
		message = fmt.Sprintf("replaced %s with the remote version; the previous local version is in .agentsync/trash", norm)
	}
	sp.baseSnapshots[norm] = toLF(remote)
	sp.clearConflict(norm)
	return protocol.ResolveConflictResponse{Resolved: true, FilePath: norm, Strategy: strategy, Message: message}, nil
}

// Conflicts returns all active shadow conflicts.
func (sp *ShadowPatcher) Conflicts() []protocol.ShadowConflict {
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	out := make([]protocol.ShadowConflict, 0, len(sp.conflicts))
	for _, c := range sp.conflicts {
		out = append(out, c)
	}
	return out
}

// ConflictsForFile returns any active shadow conflict for filePath.
func (sp *ShadowPatcher) ConflictsForFile(filePath string) []protocol.ShadowConflict {
	norm := protocol.NormalizeFilePath(filePath)
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	if c, ok := sp.conflicts[norm]; ok {
		return []protocol.ShadowConflict{c}
	}
	return nil
}

// resolveInside maps a normalized relative path to an absolute one and refuses to go through
// symbolic links, which could lead outside the workspace.
func resolveInside(root, norm string) (string, error) {
	abs := root
	parts := strings.Split(norm, "/")
	for i, part := range parts {
		abs = filepath.Join(abs, part)
		info, err := os.Lstat(abs)
		if os.IsNotExist(err) {
			break
		}
		if err != nil {
			return "", err
		}
		last := i == len(parts)-1
		if info.Mode()&fs.ModeSymlink != 0 || (last && !info.Mode().IsRegular()) || (!last && !info.IsDir()) {
			return "", fmt.Errorf("refusing to write %s: %s is not a plain file or directory", norm, strings.Join(parts[:i+1], "/"))
		}
	}
	return filepath.Join(root, filepath.FromSlash(norm)), nil
}

// writeFileAtomic replaces absPath so that readers see either the old or the new content.
// An existing file keeps its permissions. It returns errFileChanged if the file no longer is
// what the caller read (existed, oldHash).
func writeFileAtomic(absPath string, data []byte, mode fs.FileMode, existed bool, oldHash string) error {
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if info, err := os.Stat(absPath); err == nil {
		mode = info.Mode().Perm()
	}
	tmp, err := os.CreateTemp(dir, ".agentsync-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close(), os.Chmod(tmp.Name(), mode)); err != nil {
		return err
	}
	now, err := os.ReadFile(absPath)
	if (err == nil) != existed || (existed && HashBytes(now) != oldHash) {
		return errFileChanged
	}
	return os.Rename(tmp.Name(), absPath)
}

// GenerateUnifiedDiff creates a compact line-level unified diff between oldContent and newContent.
func GenerateUnifiedDiff(filePath, oldContent, newContent string) string {
	if oldContent == newContent {
		return ""
	}
	oldLines := strings.Split(oldContent, "\n")
	newLines := strings.Split(newContent, "\n")

	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	ctxStart := prefix - 2
	if ctxStart < 0 {
		ctxStart = 0
	}
	oldCtxEnd := oldEnd + 2
	if oldCtxEnd > len(oldLines) {
		oldCtxEnd = len(oldLines)
	}
	newCtxEnd := newEnd + 2
	if newCtxEnd > len(newLines) {
		newCtxEnd = len(newLines)
	}

	var b strings.Builder
	fmt.Fprintf(&b, "--- a/%s\n+++ b/%s\n@@ -%d,%d +%d,%d @@\n",
		filePath, filePath,
		ctxStart+1, oldCtxEnd-ctxStart,
		ctxStart+1, newCtxEnd-ctxStart,
	)
	for i := ctxStart; i < prefix; i++ {
		b.WriteString(" " + oldLines[i] + "\n")
	}
	for i := prefix; i < oldEnd; i++ {
		b.WriteString("-" + oldLines[i] + "\n")
	}
	for i := prefix; i < newEnd; i++ {
		b.WriteString("+" + newLines[i] + "\n")
	}
	for i := oldEnd; i < oldCtxEnd; i++ {
		b.WriteString(" " + oldLines[i] + "\n")
	}
	return b.String()
}
