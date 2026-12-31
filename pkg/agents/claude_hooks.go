package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

const claudeLocalSettings = ".claude/settings.local.json"

// SetClaudeActivityHooks adds or removes the hooks through which Claude Code tells AgentSync
// what it is doing. They go into settings.local.json, which belongs to this machine only.
// Everything else in the file is kept. It returns the file, or "" if nothing had to change.
func SetClaudeActivityHooks(workspaceRoot, binary string, on bool) (string, error) {
	path := filepath.Join(workspaceRoot, filepath.FromSlash(claudeLocalSettings))
	root := make(map[string]any)
	existing, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}
	if len(bytes.TrimSpace(existing)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(existing))
		dec.UseNumber()
		if err := dec.Decode(&root); err != nil {
			return "", fmt.Errorf("parse %s: %w", path, err)
		}
	}
	hooks, isMap := root["hooks"].(map[string]any)
	if root["hooks"] != nil && !isMap {
		return "", fmt.Errorf("%s: \"hooks\" is not an object", path)
	}
	if hooks == nil {
		hooks = make(map[string]any)
	}
	for event, groups := range hooks {
		if rest, removed := withoutOurHooks(groups); removed && len(rest) == 0 {
			delete(hooks, event)
		} else if removed {
			hooks[event] = rest
		}
	}
	if on {
		for _, event := range []string{"UserPromptSubmit", "PostToolUse", "Stop", "SubagentStop", "SessionEnd"} {
			h := claudeHook(binary)
			if event != "SessionEnd" { // Claude Code exits then and would not wait for it
				h["async"] = true
			}
			groups, isList := hooks[event].([]any)
			if hooks[event] != nil && !isList {
				return "", fmt.Errorf("%s: hooks for %s are not a list", path, event)
			}
			hooks[event] = append(groups, map[string]any{"hooks": []any{h}})
		}
	}
	if len(hooks) > 0 {
		root["hooks"] = hooks
	} else {
		delete(root, "hooks")
	}

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(root); err != nil {
		return "", err
	}
	if bytes.Equal(out.Bytes(), existing) || (len(root) == 0 && len(existing) == 0) {
		return "", nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	// Replace the file in one step: Claude Code may be reading it.
	tmp, err := os.CreateTemp(filepath.Dir(path), ".agentsync-*.tmp")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	_, err = tmp.Write(out.Bytes())
	if err := errors.Join(err, tmp.Close()); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	if on {
		keepOutOfGit(workspaceRoot, claudeLocalSettings)
	}
	return claudeLocalSettings, nil
}

func claudeHook(binary string) map[string]any {
	if binary == "" {
		binary = "agentsync"
	}
	h := map[string]any{"type": "command", "timeout": 5}
	if runtime.GOOS == "windows" {
		// There the shell may be Git Bash or PowerShell, which quote differently.
		h["command"], h["args"] = binary, []any{"hook", "claude"}
	} else {
		h["command"] = "'" + strings.ReplaceAll(binary, "'", `'\''`) + "' hook claude"
	}
	return h
}

func isOurHook(h any) bool {
	m, _ := h.(map[string]any)
	cmd, _ := m["command"].(string)
	cmd = strings.ToLower(cmd) // Windows does not care about case
	if args, ok := m["args"].([]any); ok {
		return strings.Contains(cmd, "agentsync") && len(args) == 2 && args[0] == "hook" && args[1] == "claude"
	}
	return strings.Contains(cmd, "agentsync") && strings.HasSuffix(cmd, " hook claude")
}

func withoutOurHooks(groups any) (rest []any, removed bool) {
	list, _ := groups.([]any)
	for _, g := range list {
		m, _ := g.(map[string]any)
		handlers, _ := m["hooks"].([]any)
		var keep []any
		for _, h := range handlers {
			if isOurHook(h) {
				removed = true
			} else {
				keep = append(keep, h)
			}
		}
		if len(keep) == len(handlers) {
			rest = append(rest, g)
		} else if len(keep) > 0 {
			m["hooks"] = keep
			rest = append(rest, m)
		}
	}
	return rest, removed
}

// keepOutOfGit has git ignore a file in this clone only, unless it is ignored or tracked
// already. The hooks contain a path of this machine.
func keepOutOfGit(root, file string) {
	git := func(args ...string) (string, error) {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
		return strings.TrimSpace(string(out)), err
	}
	if _, err := git("check-ignore", "-q", file); err == nil {
		return
	}
	exclude, err := git("rev-parse", "--git-path", "info/exclude")
	if err != nil {
		return // not a repository
	}
	if !filepath.IsAbs(exclude) {
		exclude = filepath.Join(root, exclude)
	}
	current, _ := os.ReadFile(exclude)
	if len(current) > 0 && !bytes.HasSuffix(current, []byte("\n")) {
		current = append(current, '\n')
	}
	if os.MkdirAll(filepath.Dir(exclude), 0o755) == nil {
		_ = os.WriteFile(exclude, append(current, file+"\n"...), 0o644)
	}
}
