package protocol

import (
	"os/exec"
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

// ScopedWorkspaceID appends the git branch to baseID when branch scoping is enabled,
// preventing agents on different branches from cross-syncing incompatible code.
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
