package agents

import (
	"os/exec"
	"path/filepath"
)

type rooCodeAdapter struct{}
type openCodeAdapter struct{}

func init() {
	Register(rooCodeAdapter{})
	Register(openCodeAdapter{})
}

func (rooCodeAdapter) Name() string        { return "roo" }
func (rooCodeAdapter) DisplayName() string { return "Roo Code" }

func (rooCodeAdapter) Detect(workspaceRoot string) bool {
	return pathExists(filepath.Join(workspaceRoot, ".roo")) ||
		pathExists(filepath.Join(workspaceRoot, ".roorules"))
}

func (rooCodeAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".roo", "mcp.json")
	rulesPath := filepath.Join(workspaceRoot, ".roorules")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "roo",
		DisplayName:  "Roo Code",
		Detected:     true,
		FilesUpdated: []string{".roo/mcp.json", ".roorules"},
	}, nil
}

func (openCodeAdapter) Name() string        { return "opencode" }
func (openCodeAdapter) DisplayName() string { return "OpenCode / Zed" }

func (openCodeAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, "opencode.json")) {
		return true
	}
	_, err := exec.LookPath("opencode")
	return err == nil
}

func (openCodeAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	rulesPath := filepath.Join(workspaceRoot, "AGENTS.md")
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "opencode",
		DisplayName:  "OpenCode / Zed",
		Detected:     true,
		FilesUpdated: []string{"AGENTS.md"},
	}, nil
}
