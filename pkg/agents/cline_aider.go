package agents

import (
	"os/exec"
	"path/filepath"
)

type clineAdapter struct{}
type aiderAdapter struct{}

func init() {
	Register(clineAdapter{})
	Register(aiderAdapter{})
}

func (clineAdapter) Name() string        { return "cline" }
func (clineAdapter) DisplayName() string { return "Cline" }

func (clineAdapter) Detect(workspaceRoot string) bool {
	return pathExists(filepath.Join(workspaceRoot, ".clinerules")) ||
		pathExists(filepath.Join(workspaceRoot, ".cline"))
}

func (clineAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".cline", "mcp.json")
	rulesPath := filepath.Join(workspaceRoot, ".clinerules")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "cline",
		DisplayName:  "Cline",
		Detected:     true,
		FilesUpdated: []string{".cline/mcp.json", ".clinerules"},
	}, nil
}

func (aiderAdapter) Name() string        { return "aider" }
func (aiderAdapter) DisplayName() string { return "Aider" }

func (aiderAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".aider.conf.yml")) {
		return true
	}
	_, err := exec.LookPath("aider")
	return err == nil
}

func (aiderAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	rulesPath := filepath.Join(workspaceRoot, "CONVENTIONS.md")
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "aider",
		DisplayName:  "Aider",
		Detected:     true,
		FilesUpdated: []string{"CONVENTIONS.md"},
	}, nil
}
