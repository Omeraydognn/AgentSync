package agents_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Omeraydognn/AgentSync/pkg/agents"
)

func TestClaudeActivityHooksLeaveEverythingElseAlone(t *testing.T) {
	dir := t.TempDir()
	_ = exec.Command("git", "-C", dir, "init", "-q").Run()
	path := filepath.Join(dir, ".claude", "settings.local.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	const mine = `{"permissions":{"allow":["Bash(a && b)"]},"big":12345678901234567890,
		"hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]}}`
	if err := os.WriteFile(path, []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	read := func() (raw string, v map[string]any) {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, &v); err != nil {
			t.Fatal(err)
		}
		return string(b), v
	}
	_, before := read()

	for range 2 { // the second time must not add anything
		if _, err := agents.SetClaudeActivityHooks(dir, "/opt/my tools/agentsync", true); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := read()
	if n := strings.Count(raw, "/opt/my tools/agentsync"); n != 5 {
		t.Errorf("want one hook for each of 5 events, got %d:\n%s", n, raw)
	}
	for _, want := range []string{"say done", "Bash(a && b)", "12345678901234567890"} {
		if !strings.Contains(raw, want) {
			t.Errorf("lost %q:\n%s", want, raw)
		}
	}
	if err := exec.Command("git", "-C", dir, "check-ignore", "-q", ".claude/settings.local.json").Run(); err != nil {
		t.Error("git would commit the hooks, which contain a path of this machine")
	}

	if _, err := agents.SetClaudeActivityHooks(dir, "/opt/my tools/agentsync", false); err != nil {
		t.Fatal(err)
	}
	if _, after := read(); !reflect.DeepEqual(before, after) {
		t.Errorf("switching off did not restore the settings: %v", after)
	}
}

func TestClaudeActivityHooksDoNotTouchABrokenFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".claude", "settings.local.json")
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	for _, broken := range []string{"{ not json", `{"hooks":[]}`, `{"hooks":{"Stop":{"x":1}}}`} {
		_ = os.WriteFile(path, []byte(broken), 0o600)
		if _, err := agents.SetClaudeActivityHooks(dir, "agentsync", true); err == nil {
			t.Errorf("%s: expected an error", broken)
		}
		if b, _ := os.ReadFile(path); string(b) != broken {
			t.Errorf("the file was changed: %s", b)
		}
	}
}
