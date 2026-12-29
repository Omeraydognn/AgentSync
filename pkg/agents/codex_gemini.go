package agents

import (
	"os"
	"os/exec"
	"path/filepath"
)

type codexAdapter struct{}
type geminiAdapter struct{}

func init() {
	Register(codexAdapter{})
	Register(geminiAdapter{})
}

func (codexAdapter) Name() string        { return "codex" }
func (codexAdapter) DisplayName() string { return "OpenAI Codex CLI" }

func (codexAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".codex")) ||
		pathExists(filepath.Join(workspaceRoot, "AGENTS.md")) {
		return true
	}
	_, err := exec.LookPath("codex")
	return err == nil
}

func (codexAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".codex", "mcp.json")
	rulesPath := filepath.Join(workspaceRoot, "AGENTS.md")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "codex",
		DisplayName:  "OpenAI Codex CLI",
		Detected:     true,
		FilesUpdated: []string{".codex/mcp.json", "AGENTS.md"},
	}, nil
}

func (geminiAdapter) Name() string        { return "gemini" }
func (geminiAdapter) DisplayName() string { return "Gemini CLI / Antigravity" }

func (geminiAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".gemini")) ||
		pathExists(filepath.Join(workspaceRoot, "GEMINI.md")) {
		return true
	}
	if home, err := os.UserHomeDir(); err == nil && pathExists(filepath.Join(home, ".gemini")) {
		return true
	}
	_, err := exec.LookPath("gemini")
	return err == nil
}

func (geminiAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	mcpPath := filepath.Join(workspaceRoot, ".gemini", "settings.json")
	rulesPath := filepath.Join(workspaceRoot, "GEMINI.md")

	if err := UpsertMCPConfig(mcpPath, opts); err != nil {
		return InitResult{}, err
	}
	if err := UpsertRuleFile(rulesPath); err != nil {
		return InitResult{}, err
	}
	return InitResult{
		AgentName:    "gemini",
		DisplayName:  "Gemini CLI / Antigravity",
		Detected:     true,
		FilesUpdated: []string{".gemini/settings.json", "GEMINI.md"},
	}, nil
}
