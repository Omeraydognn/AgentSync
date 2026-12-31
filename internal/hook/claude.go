// Package hook turns what AI agents report about themselves into activity for the team map.
package hook

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/merge"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// maxInput bounds the hook input, which contains whole files.
const maxInput = 64 << 20

// Claude reads the input Claude Code gives its hooks (https://code.claude.com/docs/en/hooks)
// and keeps only the kind of action, the file and the number of lines. It returns false if
// there is nothing to report. cwd is the directory the agent works in.
func Claude(r io.Reader, now time.Time) (rep protocol.ActivityReport, cwd string, ok bool) {
	var in struct {
		Event   string `json:"hook_event_name"`
		Session string `json:"session_id"`
		AgentID string `json:"agent_id"`
		Cwd     string `json:"cwd"`
		Tool    string `json:"tool_name"`
		Input   struct {
			FilePath     string  `json:"file_path"`
			NotebookPath string  `json:"notebook_path"`
			Path         string  `json:"path"`
			Content      string  `json:"content"`
			OldString    *string `json:"old_string"`
			NewString    string  `json:"new_string"`
			ReplaceAll   bool    `json:"replace_all"`
		} `json:"tool_input"`
		Response json.RawMessage `json:"tool_response"`
	}
	if json.NewDecoder(io.LimitReader(r, maxInput)).Decode(&in) != nil || in.Session == "" {
		return rep, "", false
	}
	id := func(agent string) string {
		sum := sha256.Sum256([]byte(in.Session + "/" + agent))
		return hex.EncodeToString(sum[:6])
	}
	rep = protocol.ActivityReport{Tool: "claude", Session: id(in.AgentID), State: protocol.AgentWorking, At: now}
	if in.AgentID != "" {
		rep.Parent = id("")
	}

	switch in.Event {
	case "UserPromptSubmit":
	case "Stop":
		rep.State = protocol.AgentWaiting
	case "SubagentStop", "SessionEnd":
		rep.State = protocol.AgentEnded
	case "PostToolUse":
		switch in.Tool {
		case "Read", "NotebookRead":
			rep.Action = protocol.ActionRead
		case "Edit", "Write", "MultiEdit", "NotebookEdit":
			rep.Action = protocol.ActionWrite
		case "Grep", "Glob", "LS":
			rep.Action = protocol.ActionSearch
		case "Bash", "PowerShell":
			rep.Action = protocol.ActionRun
		case "WebFetch", "WebSearch":
			rep.Action = protocol.ActionWeb
		case "Agent", "Task":
			rep.Action = protocol.ActionDelegate
		default:
			if strings.HasPrefix(in.Tool, "mcp__agentsync__") {
				return rep, "", false // locks are shown anyway
			}
			rep.Action = protocol.ActionOther
		}
		switch rep.Action {
		case protocol.ActionRead, protocol.ActionWrite, protocol.ActionSearch:
			for _, p := range []string{in.Input.FilePath, in.Input.NotebookPath, in.Input.Path} {
				if p != "" && rep.Path == "" {
					rep.Path = p
				}
			}
			if rep.Path != "" && !filepath.IsAbs(rep.Path) {
				rep.Path = filepath.Join(in.Cwd, rep.Path)
			}
		}
		switch {
		case in.Tool == "Edit" && in.Input.OldString != nil && !in.Input.ReplaceAll:
			rep.Added, rep.Removed, _ = merge.CountLines([]byte(*in.Input.OldString), []byte(in.Input.NewString))
		case in.Tool == "Write":
			// Only for a new file is the number of added lines known.
			var resp struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(in.Response, &resp) == nil && resp.Type == "create" {
				rep.Added, _, _ = merge.CountLines(nil, []byte(in.Input.Content))
			}
		}
	default:
		return rep, "", false
	}
	return rep, in.Cwd, true
}
