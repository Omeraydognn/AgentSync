package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/ast"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// ShadowPatcher applies incoming remote patches safely.
//
// Resolution order for an incoming remote patch:
//  1. Fast path: local file is absent, identical to remote, or unchanged from baseline -> write directly.
//  2. AST Symbol Merge path: local file diverged (e.g. another agent is editing a DIFFERENT function in
//     the same file), so we parse the local file with Tree-sitter and splice ONLY the remote SymbolPatches
//     whose local targets are untouched -> write cleanly merged file without touching local edits!
//  3. Shadow Buffer path: true same-symbol conflict (or non-AST file) -> write remote content to
//     .agentsync/shadows/<file>.shadow, preserve local disk untouched, and raise a ShadowConflict alert.
type ShadowPatcher struct {
	mu            sync.RWMutex
	workspaceRoot string
	shadowDir     string
	loopGuard     *LoopGuard
	baseSnapshots map[string][]byte
	baseHashes    map[string]string
	conflicts     map[string]protocol.ShadowConflict // keyed by normalized filePath
	astMergeCount atomic.Int64
}

// NewShadowPatcher creates a ShadowPatcher rooted at workspaceRoot.
func NewShadowPatcher(workspaceRoot string, guard *LoopGuard) *ShadowPatcher {
	return &ShadowPatcher{
		workspaceRoot: workspaceRoot,
		shadowDir:     filepath.Join(workspaceRoot, ".agentsync", "shadows"),
		loopGuard:     guard,
		baseSnapshots: make(map[string][]byte),
		baseHashes:    make(map[string]string),
		conflicts:     make(map[string]protocol.ShadowConflict),
	}
}

// ASTMergeCount returns the number of clean AST symbol-level merges performed.
func (sp *ShadowPatcher) ASTMergeCount() int64 {
	return sp.astMergeCount.Load()
}

// RecordSnapshot updates the known synchronized baseline for filePath.
func (sp *ShadowPatcher) RecordSnapshot(filePath string, content []byte) {
	norm := protocol.NormalizeFilePath(filePath)
	cp := make([]byte, len(content))
	copy(cp, content)
	hash := HashBytes(cp)

	sp.mu.Lock()
	defer sp.mu.Unlock()
	sp.baseSnapshots[norm] = cp
	sp.baseHashes[norm] = hash
}

// GetSnapshot returns the last recorded snapshot for filePath, if any.
func (sp *ShadowPatcher) GetSnapshot(filePath string) ([]byte, bool) {
	norm := protocol.NormalizeFilePath(filePath)
	sp.mu.RLock()
	defer sp.mu.RUnlock()
	b, ok := sp.baseSnapshots[norm]
	if !ok {
		return nil, false
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp, true
}

// ApplyRemotePatch applies a remote patch to disk, performs an AST symbol merge if possible,
// handles safe remote deletions (moving diverged local files to .agentsync/trash/),
// or diverts conflicting edits to the shadow buffer.
func (sp *ShadowPatcher) ApplyRemotePatch(patch protocol.PatchRecord) (applied bool, astMerged bool, conflict *protocol.ShadowConflict, err error) {
	if patch.Deleted {
		return sp.applyRemoteDelete(patch)
	}
	if patch.Content == "" && len(patch.SymbolPatches) == 0 {
		return false, false, nil, nil
	}

	norm, pathErr := protocol.SafeRelativePath(patch.FilePath)
	if pathErr != nil {
		return false, false, nil, pathErr
	}

	absPath := filepath.Join(sp.workspaceRoot, filepath.FromSlash(norm))
	remoteBytes := []byte(patch.Content)
	remoteHash := patch.ContentHash
	if remoteHash == "" && len(remoteBytes) > 0 {
		remoteHash = HashBytes(remoteBytes)
	}

	diskBytes, readErr := os.ReadFile(absPath)
	fileExists := readErr == nil

	sp.mu.Lock()
	defer sp.mu.Unlock()

	if fileExists {
		localHash := HashBytes(diskBytes)
		if remoteHash != "" && localHash == remoteHash {
			sp.baseSnapshots[norm] = remoteBytes
			sp.baseHashes[norm] = remoteHash
			delete(sp.conflicts, norm)
			return true, false, nil, nil
		}

		baseHash, hasBase := sp.baseHashes[norm]
		if !hasBase || localHash != baseHash {
			// Local file has diverged! Attempt AST symbol-level splice first.
			if len(patch.SymbolPatches) > 0 {
				if merged, ok, _ := ast.ApplySymbolPatches(norm, diskBytes, patch.SymbolPatches); ok {
					mergedHash := HashBytes(merged)
					if sp.loopGuard != nil {
						sp.loopGuard.MarkRemote(norm, mergedHash)
					}
					if err := writeFileAtomic(absPath, merged); err != nil {
						return false, false, nil, fmt.Errorf("write AST-merged file: %w", err)
					}
					// Advance the baseline ONLY by the remote symbol patches so any uncommitted
					// local symbol edits remain cleanly diffable when the local agent releases its lock.
					if prevBase, okBase := sp.baseSnapshots[norm]; okBase {
						if updatedBase, okUpd, _ := ast.ApplySymbolPatches(norm, prevBase, patch.SymbolPatches); okUpd {
							sp.baseSnapshots[norm] = updatedBase
							sp.baseHashes[norm] = HashBytes(updatedBase)
						}
					}
					delete(sp.conflicts, norm)
					sp.astMergeCount.Add(1)
					return true, true, nil, nil
				}
			}

			// True conflict (or non-AST file): divert to shadow buffer without clobbering local disk.
			if err := os.MkdirAll(sp.shadowDir, 0o755); err != nil {
				return false, false, nil, fmt.Errorf("create shadow dir: %w", err)
			}
			safeName := strings.ReplaceAll(norm, "/", "__") + ".shadow"
			shadowPath := filepath.Join(sp.shadowDir, safeName)
			if err := os.WriteFile(shadowPath, remoteBytes, 0o644); err != nil {
				return false, false, nil, fmt.Errorf("write shadow buffer: %w", err)
			}

			diff := patch.UnifiedDiff
			if diff == "" {
				diff = GenerateUnifiedDiff(norm, string(diskBytes), patch.Content)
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
			return false, false, &c, nil
		}
	}

	// Fast path: safe to apply directly to disk.
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return false, false, nil, fmt.Errorf("mkdir parent: %w", err)
	}
	if sp.loopGuard != nil {
		sp.loopGuard.MarkRemote(norm, remoteHash)
	}
	if err := writeFileAtomic(absPath, remoteBytes); err != nil {
		return false, false, nil, fmt.Errorf("write remote patch: %w", err)
	}

	sp.baseSnapshots[norm] = remoteBytes
	sp.baseHashes[norm] = remoteHash
	delete(sp.conflicts, norm)
	return true, false, nil, nil
}

// ResolveConflict resolves an active shadow conflict using keep_local, accept_remote, or mark_merged.
func (sp *ShadowPatcher) ResolveConflict(filePath, strategy string) (protocol.ResolveConflictResponse, error) {
	norm, err := protocol.SafeRelativePath(filePath)
	if err != nil {
		return protocol.ResolveConflictResponse{}, err
	}
	absPath := filepath.Join(sp.workspaceRoot, filepath.FromSlash(norm))

	sp.mu.Lock()
	defer sp.mu.Unlock()

	conflict, ok := sp.conflicts[norm]
	if !ok {
		return protocol.ResolveConflictResponse{
			Resolved: false,
			FilePath: norm,
			Strategy: strategy,
			Message:  fmt.Sprintf("no active shadow conflict for %s", norm),
		}, nil
	}

	switch strings.ToLower(strings.TrimSpace(strategy)) {
	case "accept_remote":
		remoteBytes, err := os.ReadFile(conflict.ShadowPath)
		if err != nil {
			return protocol.ResolveConflictResponse{}, fmt.Errorf("read shadow file: %w", err)
		}
		remoteHash := HashBytes(remoteBytes)
		if sp.loopGuard != nil {
			sp.loopGuard.MarkRemote(norm, remoteHash)
		}
		if err := writeFileAtomic(absPath, remoteBytes); err != nil {
			return protocol.ResolveConflictResponse{}, err
		}
		sp.baseSnapshots[norm] = remoteBytes
		sp.baseHashes[norm] = remoteHash
		_ = os.Remove(conflict.ShadowPath)
		delete(sp.conflicts, norm)
		return protocol.ResolveConflictResponse{
			Resolved: true,
			FilePath: norm,
			Strategy: "accept_remote",
			Message:  fmt.Sprintf("applied remote shadow buffer to %s and cleared conflict", norm),
		}, nil

	case "keep_local", "mark_merged":
		if diskBytes, err := os.ReadFile(absPath); err == nil {
			sp.baseSnapshots[norm] = diskBytes
			sp.baseHashes[norm] = HashBytes(diskBytes)
		}
		_ = os.Remove(conflict.ShadowPath)
		delete(sp.conflicts, norm)
		return protocol.ResolveConflictResponse{
			Resolved: true,
			FilePath: norm,
			Strategy: strategy,
			Message:  fmt.Sprintf("resolved shadow conflict on %s with strategy %q", norm, strategy),
		}, nil

	default:
		return protocol.ResolveConflictResponse{}, fmt.Errorf("invalid strategy %q (must be keep_local, accept_remote, or mark_merged)", strategy)
	}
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

// ClearConflict removes a resolved shadow conflict.
func (sp *ShadowPatcher) ClearConflict(filePath string) {
	norm := protocol.NormalizeFilePath(filePath)
	sp.mu.Lock()
	defer sp.mu.Unlock()
	delete(sp.conflicts, norm)
}

func (sp *ShadowPatcher) applyRemoteDelete(patch protocol.PatchRecord) (bool, bool, *protocol.ShadowConflict, error) {
	norm, err := protocol.SafeRelativePath(patch.FilePath)
	if err != nil {
		return false, false, nil, err
	}
	absPath := filepath.Join(sp.workspaceRoot, filepath.FromSlash(norm))
	diskBytes, readErr := os.ReadFile(absPath)
	if os.IsNotExist(readErr) {
		sp.mu.Lock()
		delete(sp.baseSnapshots, norm)
		delete(sp.baseHashes, norm)
		delete(sp.conflicts, norm)
		sp.mu.Unlock()
		return true, false, nil, nil
	}
	if readErr != nil {
		return false, false, nil, readErr
	}

	sp.mu.Lock()
	defer sp.mu.Unlock()

	localHash := HashBytes(diskBytes)
	baseHash, hasBase := sp.baseHashes[norm]
	if sp.loopGuard != nil {
		sp.loopGuard.MarkRemote(norm, "DELETED")
	}

	// If the local file had uncommitted edits, safely move it to .agentsync/trash/ instead of destroying work.
	if hasBase && localHash != baseHash {
		trashDir := filepath.Join(sp.workspaceRoot, ".agentsync", "trash")
		if err := os.MkdirAll(trashDir, 0o755); err != nil {
			return false, false, nil, err
		}
		trashPath := filepath.Join(trashDir, strings.ReplaceAll(norm, "/", "__")+".bak")
		_ = os.WriteFile(trashPath, diskBytes, 0o644)
	}

	if err := os.Remove(absPath); err != nil && !os.IsNotExist(err) {
		return false, false, nil, err
	}
	delete(sp.baseSnapshots, norm)
	delete(sp.baseHashes, norm)
	delete(sp.conflicts, norm)
	return true, false, nil, nil
}

func writeFileAtomic(absPath string, data []byte) error {
	dir := filepath.Dir(absPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".agentsync-tmp-*")
	if err != nil {
		return os.WriteFile(absPath, data, 0o644)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, absPath); err != nil {
		_ = os.Remove(tmpName)
		return os.WriteFile(absPath, data, 0o644)
	}
	return nil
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
