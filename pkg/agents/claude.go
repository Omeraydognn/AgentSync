package agents

import (
	"os/exec"
	"path/filepath"
)

type claudeAdapter struct{}

func init() { Register(claudeAdapter{}) }

func (claudeAdapter) Name() string        { return "claude" }
func (claudeAdapter) DisplayName() string { return "Claude Code" }

func (claudeAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".mcp.json")) ||
		pathExists(filepath.Join(workspaceRoot, "CLAUDE.md")) ||
		pathExists(filepath.Join(workspaceRoot, ".claude")) {
		return true
	}
	_, err := exec.LookPath("claude")
	return err == nil
}

func (claudeAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".mcp.json")
	rulesPath := filepath.Join(workspaceRoot, "CLAUDE.md")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "claude",
		DisplayName:  "Claude Code",
		Detected:     true,
		FilesUpdated: []string{".mcp.json", "CLAUDE.md"},
	}, nil
}
