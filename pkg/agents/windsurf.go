package agents

import (
	"os"
	"os/exec"
	"path/filepath"
)

type windsurfAdapter struct{}

func init() { Register(windsurfAdapter{}) }

func (windsurfAdapter) Name() string        { return "windsurf" }
func (windsurfAdapter) DisplayName() string { return "Windsurf" }

func (windsurfAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".windsurf")) ||
		pathExists(filepath.Join(workspaceRoot, ".windsurfrules")) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && pathExists(filepath.Join(home, ".codeium", "windsurf")) {
		return true
	}
	_, err := exec.LookPath("windsurf")
	return err == nil
}

func (windsurfAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".windsurf", "mcp.json")
	rulesPath := filepath.Join(workspaceRoot, ".windsurfrules")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "windsurf",
		DisplayName:  "Windsurf",
		Detected:     true,
		FilesUpdated: []string{".windsurf/mcp.json", ".windsurfrules"},
	}, nil
}
