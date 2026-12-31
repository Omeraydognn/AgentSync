package hook

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestClaude(t *testing.T) {
	file := filepath.Join(t.TempDir(), "main.go")
	edit := map[string]any{"file_path": file, "old_string": "a\nb\nc\n", "new_string": "a\nX\nY\nc\n"}
	tests := []struct {
		name           string
		input          map[string]any
		ok             bool
		state, action  string
		path           string
		added, removed int
	}{
		{"prompt", map[string]any{"hook_event_name": "UserPromptSubmit", "prompt": "SECRET"}, true, "working", "", "", 0, 0},
		{"stop", map[string]any{"hook_event_name": "Stop"}, true, "waiting", "", "", 0, 0},
		{"end", map[string]any{"hook_event_name": "SessionEnd"}, true, "ended", "", "", 0, 0},
		{"unknown event", map[string]any{"hook_event_name": "Notification"}, false, "", "", "", 0, 0},
		{"read", tool("Read", map[string]any{"file_path": file}, nil), true, "working", "read", file, 0, 0},
		{"edit", tool("Edit", edit, nil), true, "working", "write", file, 2, 1},
		{"new file", tool("Write", map[string]any{"file_path": file, "content": "SECRET\n2\n"}, map[string]any{"type": "create"}), true, "working", "write", file, 2, 0},
		{"overwritten file", tool("Write", map[string]any{"file_path": file, "content": "SECRET\n2\n"}, map[string]any{"type": "update"}), true, "working", "write", file, 0, 0},
		{"command", tool("Bash", map[string]any{"command": "echo SECRET", "description": "SECRET"}, nil), true, "working", "run", "", 0, 0},
		{"search", tool("Grep", map[string]any{"pattern": "SECRET"}, nil), true, "working", "search", "", 0, 0},
		{"web", tool("WebFetch", map[string]any{"url": "https://SECRET"}, nil), true, "working", "web", "", 0, 0},
		{"other tool", tool("mcp__SECRET__x", nil, nil), true, "working", "other", "", 0, 0},
		{"our own tool", tool("mcp__agentsync__workspace_pulse", nil, nil), false, "", "", "", 0, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.input["session_id"] = "session-SECRET"
			in, _ := json.Marshal(tt.input)
			rep, _, ok := Claude(strings.NewReader(string(in)), time.Now())
			if ok != tt.ok {
				t.Fatalf("ok = %v", ok)
			}
			if !ok {
				return
			}
			if rep.State != tt.state || rep.Action != tt.action || rep.Path != tt.path || rep.Added != tt.added || rep.Removed != tt.removed {
				t.Errorf("got %+v", rep)
			}
			if out, _ := json.Marshal(rep); strings.Contains(string(out), "SECRET") {
				t.Errorf("the report leaks what the agent works with: %s", out)
			}
		})
	}
	for _, bad := range []string{"", "{", "[]", `{"hook_event_name":"Stop"}`} {
		if _, _, ok := Claude(strings.NewReader(bad), time.Now()); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

func tool(name string, input, response map[string]any) map[string]any {
	return map[string]any{"hook_event_name": "PostToolUse", "tool_name": name, "tool_input": input, "tool_response": response}
}
