package agents

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

const (
	ruleStartMarker = "<!-- AGENTSYNC:START -->"
	ruleEndMarker   = "<!-- AGENTSYNC:END -->"
)

// SystemPromptInstructions is injected into CLAUDE.md, .cursorrules, .windsurfrules, etc.
const SystemPromptInstructions = `<!-- AGENTSYNC:START -->
## AgentSync Real-Time Coordination Protocol (MANDATORY)

This repository uses **AgentSync** to coordinate multiple AI coding agents working in parallel across different machines.

Before modifying ANY code file:
1. Call ` + "`workspace_pulse()`" + ` at the start of your task to see active teammates, locked symbols, and any shadow conflicts.
2. Call ` + "`acquire_symbol_lock(file_path, symbol_name, intent)`" + ` **BEFORE** editing any function, class, method, or file.
   - Prefer symbol-level locks (e.g. ` + "`symbol_name: \"VerifyToken\"`" + `) so teammates can safely edit other functions in the same file.
   - If the lock is denied, DO NOT edit that symbol. Read the blocking agent's intent and either work on another task or wait.
3. If ` + "`workspace_pulse()`" + ` shows recent peer changes or a shadow conflict on a file you plan to touch, call ` + "`pull_peer_context(file_path)`" + ` first to inspect the remote diff and merge safely, then call ` + "`resolve_shadow_conflict(file_path, strategy)`" + ` (` + "`mark_merged`" + `, ` + "`accept_remote`" + `, or ` + "`keep_local`" + `).
4. Immediately after finishing your edit, call ` + "`release_symbol_lock(file_path, symbol_name, summary)`" + ` with a concise summary so peer agents receive your AST symbol patch, intent log, and diff.
<!-- AGENTSYNC:END -->`

// InitOptions configures how `agentsync init` writes agent configuration files.
type InitOptions struct {
	BinaryPath   string // defaults to "agentsync"; absolute path recommended for GUI apps
	WorkspaceID  string
	ServerURL    string
	GlobalConfig bool // When true, also updates user-global MCP configs (e.g. Antigravity, Codex, Windsurf)
}

// InitResult reports what an agent adapter wrote or updated.
type InitResult struct {
	AgentName    string
	DisplayName  string
	Detected     bool
	FilesUpdated []string
}

// Adapter is implemented by each AI coding agent integration in pkg/agents/.
// Contributors can add support for a new agent by implementing this interface
// and calling agents.Register(...) in an init() function.
type Adapter interface {
	Name() string
	DisplayName() string
	Detect(workspaceRoot string) bool
	Configure(workspaceRoot string, opts InitOptions) (InitResult, error)
}

var (
	regMu    sync.RWMutex
	adapters = make(map[string]Adapter)
)

// Register registers an agent adapter.
func Register(a Adapter) {
	regMu.Lock()
	defer regMu.Unlock()
	adapters[strings.ToLower(a.Name())] = a
}

// All returns all registered adapters sorted by name.
func All() []Adapter {
	regMu.RLock()
	defer regMu.RUnlock()
	out := make([]Adapter, 0, len(adapters))
	for _, a := range adapters {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// Get returns a single registered adapter by name.
func Get(name string) (Adapter, bool) {
	regMu.RLock()
	defer regMu.RUnlock()
	a, ok := adapters[strings.ToLower(name)]
	return a, ok
}

// UpsertMCPConfig merges an "agentsync" MCP server entry into a standard mcpServers JSON file.
func UpsertMCPConfig(configPath string, opts InitOptions) error {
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

	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = make(map[string]any)
	}

	args := []string{"mcp"}
	servers["agentsync"] = map[string]any{
		"command": bin,
		"args":    args,
	}
	root["mcpServers"] = servers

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

const (
	tomlStartMarker = "# AGENTSYNC:START"
	tomlEndMarker   = "# AGENTSYNC:END"
)

// UpsertCodexTOML idempotently inserts or updates [mcp_servers.agentsync] in a Codex config.toml file
// without disturbing any other Codex settings.
func UpsertCodexTOML(configPath string, opts InitOptions) error {
	bin := opts.BinaryPath
	if bin == "" {
		bin = "agentsync"
	}
	block := fmt.Sprintf("%s\n[mcp_servers.agentsync]\ncommand = %q\nargs = [\"mcp\"]\n%s",
		tomlStartMarker, bin, tomlEndMarker)

	var current string
	if b, err := os.ReadFile(configPath); err == nil {
		current = string(b)
	}

	var updated string
	startIdx := strings.Index(current, tomlStartMarker)
	endIdx := strings.Index(current, tomlEndMarker)
	switch {
	case startIdx >= 0 && endIdx > startIdx:
		updated = current[:startIdx] + block + current[endIdx+len(tomlEndMarker):]
	case strings.Contains(current, "[mcp_servers.agentsync]"):
		// Already configured manually by user; preserve their custom block.
		return nil
	case strings.TrimSpace(current) == "":
		updated = block + "\n"
	default:
		updated = strings.TrimRight(current, "\n") + "\n\n" + block + "\n"
	}

	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(configPath, []byte(updated), 0o600)
}

// UpsertRuleFile idempotently inserts or updates the AgentSync instruction block in a rules/prompt file.
func UpsertRuleFile(rulePath string) error {
	var current string
	if b, err := os.ReadFile(rulePath); err == nil {
		current = string(b)
	}

	var updated string
	startIdx := strings.Index(current, ruleStartMarker)
	endIdx := strings.Index(current, ruleEndMarker)

	switch {
	case startIdx >= 0 && endIdx > startIdx:
		updated = current[:startIdx] + SystemPromptInstructions + current[endIdx+len(ruleEndMarker):]
	case strings.TrimSpace(current) == "":
		updated = SystemPromptInstructions + "\n"
	default:
		updated = strings.TrimRight(current, "\n") + "\n\n" + SystemPromptInstructions + "\n"
	}

	if err := os.MkdirAll(filepath.Dir(rulePath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(rulePath, []byte(updated), 0o644)
}

func pathExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}
