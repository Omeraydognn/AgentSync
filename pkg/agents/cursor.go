package agents

import (
	"os"
	"os/exec"
	"path/filepath"
)

type cursorAdapter struct{}

func init() { Register(cursorAdapter{}) }

func (cursorAdapter) Name() string        { return "cursor" }
func (cursorAdapter) DisplayName() string { return "Cursor" }

func (cursorAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".cursor")) ||
		pathExists(filepath.Join(workspaceRoot, ".cursorrules")) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && pathExists(filepath.Join(home, ".cursor")) {
		return true
	}
	_, err := exec.LookPath("cursor")
	return err == nil
}

func (cursorAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".cursor", "mcp.json")
	rulesPath := filepath.Join(workspaceRoot, ".cursorrules")
	mdcPath := filepath.Join(workspaceRoot, ".cursor", "rules", "agentsync.mdc")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(mdcPath), 0o755); err != nil {
		return InitResult{}, err
	}
	mdcContent := "---\ndescription: AgentSync mandatory real-time multi-agent coordination rules\nalwaysApply: true\n---\n\n" + SystemPromptInstructions + "\n"
	if err := os.WriteFile(mdcPath, []byte(mdcContent), 0o644); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "cursor",
		DisplayName:  "Cursor",
		Detected:     true,
		FilesUpdated: []string{".cursor/mcp.json", ".cursor/rules/agentsync.mdc", ".cursorrules"},
	}, nil
}
