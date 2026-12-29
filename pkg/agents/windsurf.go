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
	var updated []string

	mcpPath := filepath.Join(workspaceRoot, ".windsurf", "mcp.json")
	rulesPath := filepath.Join(workspaceRoot, ".windsurfrules")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	updated = append(updated, ".windsurf/mcp.json")

	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	updated = append(updated, ".windsurfrules")

	// Global Windsurf MCP config (~/.codeium/windsurf/mcp_config.json) when installed.
	if opts.GlobalConfig {
		if home, err := os.UserHomeDir(); err == nil {
			wsDir := filepath.Join(home, ".codeium", "windsurf")
			if pathExists(wsDir) {
				if err := UpsertMCPConfig(filepath.Join(wsDir, "mcp_config.json"), opts); err != nil {
					return InitResult{}, err
				}
				updated = append(updated, "~/.codeium/windsurf/mcp_config.json")
			}
		}
	}

	return InitResult{
		AgentName:    "windsurf",
		DisplayName:  "Windsurf",
		Detected:     true,
		FilesUpdated: updated,
	}, nil
}
