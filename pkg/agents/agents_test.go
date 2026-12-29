package agents_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Omeraydognn/AgentSync/pkg/agents"
)

func TestAllElevenAgentAdaptersConfigureIdempotently(t *testing.T) {
	dir := t.TempDir()

	// Pre-populate .mcp.json with another MCP server to verify non-destructive merge.
	existingMCP := `{"mcpServers":{"filesystem":{"command":"npx","args":["-y","@modelcontextprotocol/server-filesystem"]}}}`
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(existingMCP), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pre-populate .codex/config.toml with existing Codex settings to verify non-destructive TOML merge.
	if err := os.MkdirAll(filepath.Join(dir, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".codex", "config.toml"), []byte("model = \"gpt-5-codex\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	opts := agents.InitOptions{
		BinaryPath:   "/usr/local/bin/agentsync",
		WorkspaceID:  "demo-repo",
		ServerURL:    "wss://agentsync-server.onrender.com/ws",
		GlobalConfig: false, // keep unit tests isolated from user home dir
	}

	expectedAgents := []string{
		"antigravity", "claude", "cursor", "copilot", "windsurf",
		"codex", "gemini", "cline", "roo", "aider", "opencode",
	}

	for _, name := range expectedAgents {
		adapter, ok := agents.Get(name)
		if !ok {
			t.Fatalf("expected adapter %q to be registered", name)
		}
		if _, err := adapter.Configure(dir, opts); err != nil {
			t.Fatalf("configure %s (1st): %v", name, err)
		}
		if _, err := adapter.Configure(dir, opts); err != nil {
			t.Fatalf("configure %s (2nd): %v", name, err)
		}
	}

	// Verify .mcp.json preserved "filesystem" AND added "agentsync".
	raw, err := os.ReadFile(filepath.Join(dir, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]map[string]any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed["mcpServers"]["filesystem"]; !ok {
		t.Fatalf("expected existing filesystem MCP server to be preserved")
	}
	if _, ok := parsed["mcpServers"]["agentsync"]; !ok {
		t.Fatalf("expected agentsync MCP server to be added")
	}

	// Verify Codex .codex/config.toml preserved existing model AND added [mcp_servers.agentsync] once.
	codexTOML, err := os.ReadFile(filepath.Join(dir, ".codex", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	tomlStr := string(codexTOML)
	if !strings.Contains(tomlStr, `model = "gpt-5-codex"`) {
		t.Fatalf("expected existing Codex config to be preserved, got:\n%s", tomlStr)
	}
	if count := strings.Count(tomlStr, "[mcp_servers.agentsync]"); count != 1 {
		t.Fatalf("expected exactly 1 [mcp_servers.agentsync] block in .codex/config.toml, got %d", count)
	}

	// Verify VS Code / Copilot .vscode/mcp.json uses "servers".
	vsRaw, err := os.ReadFile(filepath.Join(dir, ".vscode", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vsParsed map[string]map[string]any
	if err := json.Unmarshal(vsRaw, &vsParsed); err != nil {
		t.Fatal(err)
	}
	if _, ok := vsParsed["servers"]["agentsync"]; !ok {
		t.Fatalf("expected agentsync entry under 'servers' in .vscode/mcp.json")
	}

	// Verify rule files each have exactly one AgentSync marker block.
	for _, f := range []string{"CLAUDE.md", "AGENTS.md", ".cursorrules", "GEMINI.md", ".agents/rules/agentsync.md"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if count := strings.Count(string(b), "<!-- AGENTSYNC:START -->"); count != 1 {
			t.Fatalf("expected exactly 1 AGENTSYNC block in %s, got %d", f, count)
		}
	}
}
