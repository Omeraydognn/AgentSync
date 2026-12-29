package agents_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Omeraydognn/AgentSync/pkg/agents"
)

func TestAllTenAgentAdaptersConfigureIdempotently(t *testing.T) {
	dir := t.TempDir()

	// Pre-populate .mcp.json with another MCP server to verify non-destructive merge.
	existingMCP := `{"mcpServers":{"filesystem":{"command":"npx","args":["-y","@modelcontextprotocol/server-filesystem"]}}}`
	if err := os.WriteFile(filepath.Join(dir, ".mcp.json"), []byte(existingMCP), 0o644); err != nil {
		t.Fatal(err)
	}

	opts := agents.InitOptions{
		BinaryPath:  "agentsync",
		WorkspaceID: "demo-repo",
		ServerURL:   "ws://localhost:8765/ws",
	}

	expectedAgents := []string{
		"claude", "cursor", "copilot", "windsurf",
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

	// Verify CLAUDE.md and AGENTS.md each have exactly one AgentSync marker block.
	for _, f := range []string{"CLAUDE.md", "AGENTS.md", ".cursorrules", "GEMINI.md"} {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		if count := strings.Count(string(b), "<!-- AGENTSYNC:START -->"); count != 1 {
			t.Fatalf("expected exactly 1 AGENTSYNC block in %s, got %d", f, count)
		}
	}
}
