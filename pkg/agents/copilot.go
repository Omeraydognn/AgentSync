package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type copilotAdapter struct{}

func init() { Register(copilotAdapter{}) }

func (copilotAdapter) Name() string        { return "copilot" }
func (copilotAdapter) DisplayName() string { return "GitHub Copilot (VS Code)" }

func (copilotAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".vscode")) ||
		pathExists(filepath.Join(workspaceRoot, ".github", "copilot-instructions.md")) {
		return true
	}
	_, err := exec.LookPath("code")
	return err == nil
}

func (copilotAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".vscode", "mcp.json")
	rulesPath := filepath.Join(workspaceRoot, ".github", "copilot-instructions.md")

	if err := upsertVSCodeMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "copilot",
		DisplayName:  "GitHub Copilot (VS Code)",
		Detected:     true,
		FilesUpdated: []string{".vscode/mcp.json", ".github/copilot-instructions.md"},
	}, nil
}

// VS Code / Copilot uses top-level "servers" with "type": "stdio".
func upsertVSCodeMCPConfig(configPath string, opts InitOptions) error {
	bin := opts.BinaryPath
	if bin == "" {
		bin = "agentsync"
	}
	root := make(map[string]any)
	if existing, err := os.ReadFile(configPath); err == nil && len(strings.TrimSpace(string(existing))) > 0 {
		if err := json.Unmarshal(existing, &root); err != nil {
			return fmt.Errorf("parse existing %s: %w", configPath, err)
		}
	}
	servers, ok := root["servers"].(map[string]any)
	if !ok || servers == nil {
		servers = make(map[string]any)
	}
	args := []string{"mcp"}
	if opts.WorkspaceID != "" {
		args = append(args, "--workspace", opts.WorkspaceID)
	}
	servers["agentsync"] = map[string]any{
		"type":    "stdio",
		"command": bin,
		"args":    args,
	}
	root["servers"] = servers

	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return err
	}
	formatted, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	formatted = append(formatted, '\n')
	return os.WriteFile(configPath, formatted, 0o644)
}
