package daemon

import (
	"path"
	"strings"
)

// maxSyncFileBytes is the largest file that is synced. Together with base64 and the previous
// version needed for merging it must fit into one 4 MiB WebSocket message.
const maxSyncFileBytes = 1 << 20

func shouldIgnoreDir(name string) bool {
	switch name {
	case ".git", ".agentsync", "node_modules", "vendor", "dist", "build", ".next", "__pycache__", ".venv", "venv", "target":
		return true
	}
	return false
}

// neverSync reports files that are neither sent nor accepted, whatever .gitignore says:
//   - dependency and build directories, editor temporary files;
//   - secrets;
//   - tool configuration that makes programs run commands. Accepting it from the network would
//     let a teammate's machine run code on this one, and it contains machine-specific paths.
func neverSync(norm string) bool {
	lower := strings.ToLower(norm)
	parts := strings.Split(lower, "/")
	name := parts[len(parts)-1]
	for _, dir := range parts[:len(parts)-1] {
		if shouldIgnoreDir(dir) {
			return true
		}
		switch dir {
		case ".vscode", ".idea", ".claude", ".cursor", ".codex", ".gemini", ".cline", ".roo", ".windsurf", ".ssh", ".aws", ".gnupg", ".husky", ".direnv":
			return true
		}
	}

	switch name {
	case ".git", // worktrees and submodules have a .git file
		".ds_store", "thumbs.db",
		".envrc", ".netrc", ".npmrc", ".pypirc", ".git-credentials", ".htpasswd", "credentials.json", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519",
		".mcp.json", "opencode.json", ".aider.conf.yml", ".pre-commit-config.yaml":
		return true
	}
	if strings.HasPrefix(name, ".env") {
		switch path.Ext(name) {
		case ".example", ".sample", ".template":
			return false
		}
		return name == ".env" || strings.HasPrefix(name, ".env.")
	}
	switch path.Ext(name) {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".tfstate", ".swp", ".swo", ".swx", ".tmp":
		return true
	}
	return strings.HasSuffix(name, "~") || strings.HasPrefix(name, ".#") || strings.HasPrefix(name, ".agentsync-tmp-")
}
