package agents

import (
	"os"
	"path/filepath"
)

type antigravityAdapter struct{}

func init() { Register(antigravityAdapter{}) }

func (antigravityAdapter) Name() string        { return "antigravity" }
func (antigravityAdapter) DisplayName() string { return "Google Antigravity" }

func (antigravityAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".agents")) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && pathExists(filepath.Join(home, ".gemini", "antigravity")) {
		return true
	}
	return false
}

func (antigravityAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	var updated []string

	// Workspace-level rules for Antigravity (.agents/rules/agentsync.md + universal AGENTS.md).
	rulePath := filepath.Join(workspaceRoot, ".agents", "rules", "agentsync.md")
	if err := UpsertRuleFile(rulePath); err != nil {
		return InitResult{}, err
	}
	updated = append(updated, ".agents/rules/agentsync.md")

	if err := UpsertRuleFile(filepath.Join(workspaceRoot, "AGENTS.md")); err != nil {
		return InitResult{}, err
	}
	updated = append(updated, "AGENTS.md")

	// Global Antigravity MCP config (~/.gemini/antigravity/mcp_config.json).
	if opts.GlobalConfig {
		if home, err := os.UserHomeDir(); err == nil {
			agyDir := filepath.Join(home, ".gemini", "antigravity")
			if pathExists(agyDir) {
				mcpPath := filepath.Join(agyDir, "mcp_config.json")
				if err := UpsertMCPConfig(mcpPath, opts); err != nil {
					return InitResult{}, err
				}
				updated = append(updated, "~/.gemini/antigravity/mcp_config.json")
			}
		}
	}

	return InitResult{
		AgentName:    "antigravity",
		DisplayName:  "Google Antigravity",
		Detected:     true,
		FilesUpdated: updated,
	}, nil
}
