package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"os/exec"
	"path/filepath"
	"strings"
)

// DetectGitBranch returns the active git branch for dir, or "" if not a git repository.
func DetectGitBranch(dir string) string {
	cmd := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(string(out))
	if branch == "" || branch == "HEAD" {
		return ""
	}
	return branch
}

// NormalizeGitRemote canonicalizes SSH and HTTPS git remote URLs so teammates
// who cloned via SSH (git@github.com:org/repo.git) and HTTPS (https://github.com/org/repo.git)
// derive the exact same canonical repository identity.
func NormalizeGitRemote(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimSuffix(s, "/")
	s = strings.TrimSuffix(s, ".git")
	s = strings.ToLower(s)

	for _, prefix := range []string{"https://", "http://", "ssh://", "git://"} {
		s = strings.TrimPrefix(s, prefix)
	}
	// Strip credentials or git@ user prefix.
	if at := strings.Index(s, "@"); at >= 0 {
		s = s[at+1:]
	}
	// Convert SCP-style host:org/repo to host/org/repo.
	s = strings.Replace(s, ":", "/", 1)
	return strings.Trim(s, "/")
}

// GitRemoteOrigin returns the raw git remote origin URL for dir, or "".
func GitRemoteOrigin(dir string) string {
	cmd := exec.Command("git", "-C", dir, "remote", "get-url", "origin")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// DeriveWorkspaceID computes an opaque, privacy-preserving workspace identifier
// from the repository's git remote origin URL using SHA-256.
// All teammates on the same repository automatically share the same private room
// without exposing the repository name or org to the coordination server.
func DeriveWorkspaceID(dir string) string {
	if raw := GitRemoteOrigin(dir); raw != "" {
		norm := NormalizeGitRemote(raw)
		if norm != "" {
			sum := sha256.Sum256([]byte("agentsync-v1:" + norm))
			return "ws-" + hex.EncodeToString(sum[:8])
		}
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		abs = dir
	}
	base := strings.ToLower(filepath.Base(abs))
	sum := sha256.Sum256([]byte("agentsync-local:" + base))
	return "ws-" + hex.EncodeToString(sum[:6])
}

// ScopedWorkspaceID appends the git branch to baseID when branch scoping is enabled,
// preventing agents on different branches from cross-syncing incompatible state.
func ScopedWorkspaceID(baseID, branch string, scopeByBranch bool) string {
	base := strings.TrimSpace(baseID)
	if base == "" {
		base = "default"
	}
	if !scopeByBranch || strings.TrimSpace(branch) == "" {
		return base
	}
	if strings.Contains(base, "@") {
		return base
	}
	cleanBranch := strings.ReplaceAll(strings.TrimSpace(branch), " ", "-")
	return base + "@" + cleanBranch
}
