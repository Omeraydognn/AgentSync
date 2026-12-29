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
	if home, err := os.UserHomeDir(); err == nil && pathExists(filepath.Join(home, ".codex")) {
		return true
	}
	_, err := exec.LookPath("codex")
	return err == nil
}

func (codexAdapter) Configure(workspaceRoot string, opts InitOptions) (InitResult, error) {
	var updated []string

	// Project-level Codex TOML config (.codex/config.toml) + AGENTS.md.
	projTOML := filepath.Join(workspaceRoot, ".codex", "config.toml")
	if err := UpsertCodexTOML(projTOML, opts); err != nil {
		return InitResult{}, err
	}
	updated = append(updated, ".codex/config.toml")

	if err := UpsertRuleFile(filepath.Join(workspaceRoot, "AGENTS.md")); err != nil {
		return InitResult{}, err
	}
	updated = append(updated, "AGENTS.md")

	// Global Codex config (~/.codex/config.toml) when installed on this machine.
	if opts.GlobalConfig {
		if home, err := os.UserHomeDir(); err == nil && pathExists(filepath.Join(home, ".codex")) {
			globalTOML := filepath.Join(home, ".codex", "config.toml")
			if err := UpsertCodexTOML(globalTOML, opts); err != nil {
				return InitResult{}, err
			}
			updated = append(updated, "~/.codex/config.toml")
		}
	}

	return InitResult{
		AgentName:    "codex",
		DisplayName:  "OpenAI Codex CLI",
		Detected:     true,
		FilesUpdated: updated,
	}, nil
}

func (geminiAdapter) Name() string        { return "gemini" }
func (geminiAdapter) DisplayName() string { return "Gemini CLI" }

func (geminiAdapter) Detect(workspaceRoot string) bool {
	if pathExists(filepath.Join(workspaceRoot, ".gemini")) ||
		pathExists(filepath.Join(workspaceRoot, "GEMINI.md")) {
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
		DisplayName:  "Gemini CLI",
		Detected:     true,
		FilesUpdated: []string{".gemini/settings.json", "GEMINI.md"},
	}, nil
}
