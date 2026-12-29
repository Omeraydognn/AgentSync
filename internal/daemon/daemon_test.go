package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/daemon"
	"github.com/Omeraydognn/AgentSync/internal/mcp"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
	"github.com/Omeraydognn/AgentSync/internal/server"
	_ "github.com/Omeraydognn/AgentSync/pkg/languages"
)

func TestLoopGuardSuppressesRemoteEcho(t *testing.T) {
	g := daemon.NewLoopGuard(2 * time.Second)
	hash := daemon.HashBytes([]byte("remote content"))
	g.MarkRemote("src/app.go", hash)

	if !g.ShouldSuppress("src/app.go", hash) {
		t.Fatalf("expected remote hash to be suppressed")
	}
	if g.ShouldSuppress("src/app.go", daemon.HashBytes([]byte("different local edit"))) {
		t.Fatalf("expected different local hash NOT to be suppressed")
	}
}

func TestShadowPatcherDivertsConflictingLocalEditsAndResolves(t *testing.T) {
	ws := t.TempDir()
	guard := daemon.NewLoopGuard(5 * time.Second)
	sp := daemon.NewShadowPatcher(ws, guard)

	base := []byte("package main\nfunc Hello() string { return \"v1\" }\n")
	filePath := filepath.Join(ws, "main.go")
	if err := os.WriteFile(filePath, base, 0o644); err != nil {
		t.Fatal(err)
	}
	sp.RecordSnapshot("main.go", base)

	// Simulate unsaved/diverged local edit on the SAME symbol Hello.
	localEdit := []byte("package main\nfunc Hello() string { return \"local-wip\" }\n")
	if err := os.WriteFile(filePath, localEdit, 0o644); err != nil {
		t.Fatal(err)
	}

	remoteContent := "package main\nfunc Hello() string { return \"remote-v2\" }\n"
	applied, astMerged, conflict, err := sp.ApplyRemotePatch(protocol.PatchRecord{
		FilePath:    "main.go",
		SymbolName:  "Hello",
		Developer:   "bob",
		Agent:       "cursor",
		Summary:     "update greeting to v2",
		Content:     remoteContent,
		ContentHash: daemon.HashBytes([]byte(remoteContent)),
	})
	if err != nil {
		t.Fatalf("ApplyRemotePatch error: %v", err)
	}
	if applied || astMerged {
		t.Fatalf("expected true same-symbol conflict NOT to overwrite local file")
	}
	if conflict == nil {
		t.Fatalf("expected ShadowConflict to be returned")
	}

	// Verify local disk was preserved untouched.
	diskNow, _ := os.ReadFile(filePath)
	if string(diskNow) != string(localEdit) {
		t.Fatalf("local file was clobbered: got %q", string(diskNow))
	}

	// Resolve with accept_remote -> disk should now match remoteContent and conflict cleared.
	res, err := sp.ResolveConflict("main.go", "accept_remote")
	if err != nil || !res.Resolved {
		t.Fatalf("ResolveConflict failed: %+v (err=%v)", res, err)
	}
	diskAfter, _ := os.ReadFile(filePath)
	if string(diskAfter) != remoteContent {
		t.Fatalf("expected remoteContent after accept_remote, got %q", string(diskAfter))
	}
	if len(sp.Conflicts()) != 0 {
		t.Fatalf("expected 0 remaining shadow conflicts")
	}
}

func TestFourDevelopersFourAgentsSameFileParallelASTMerge(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	silentLog := log.New(io.Discard, "", 0)
	const secretToken = "team-prod-token-999"

	// 1. Start Zero-Knowledge Central Server (AllowCodeSync: FALSE — server NEVER sees plaintext code!).
	srv := server.New(server.Config{
		ListenAddr:    "127.0.0.1:0",
		AuthToken:     secretToken,
		AllowCodeSync: false,
		DefaultTTL:    60 * time.Second,
		SweepInterval: 500 * time.Millisecond,
		Logger:        silentLog,
	})
	go func() { _ = srv.Start(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for strings.HasSuffix(srv.Addr(), ":0") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	wsURL := "ws://" + srv.Addr() + "/ws"

	// 2. Shared initial file on all 4 developer machines.
	initialFile := `package billing

func FuncA() string {
	return "v0-A"
}

func FuncB() string {
	return "v0-B"
}

func FuncC() string {
	return "v0-C"
}

func FuncD() string {
	return "v0-D"
}
`

	type member struct {
		dev    string
		agent  string
		fnName string
		oldVal string
		newVal string
		dir    string
		daemon *daemon.Daemon
		mcpSrv *mcp.Server
	}

	team := []*member{
		{dev: "alice", agent: "claude-code", fnName: "FuncA", oldVal: `"v0-A"`, newVal: `"alice-claude-A"`},
		{dev: "bob", agent: "cursor", fnName: "FuncB", oldVal: `"v0-B"`, newVal: `"bob-cursor-B"`},
		{dev: "carol", agent: "windsurf", fnName: "FuncC", oldVal: `"v0-C"`, newVal: `"carol-windsurf-C"`},
		{dev: "dave", agent: "copilot", fnName: "FuncD", oldVal: `"v0-D"`, newVal: `"dave-copilot-D"`},
	}

	for _, m := range team {
		m.dir = t.TempDir()
		if err := os.WriteFile(filepath.Join(m.dir, "billing.go"), []byte(initialFile), 0o644); err != nil {
			t.Fatal(err)
		}
		d, err := daemon.New(daemon.Config{
			WorkspaceRoot: m.dir,
			WorkspaceID:   "fintech-core",
			SyncCode:      false,
			E2EEKey:       "team-e2ee-master-secret",
			Developer:     m.dev,
			Agent:         m.agent,
			ServerURL:     wsURL,
			AuthToken:     secretToken,
			SocketPath:    filepath.Join(os.TempDir(), fmt.Sprintf("agentsync-4team-%s-%d.sock", m.dev, time.Now().UnixNano())),
			Logger:        silentLog,
		})
		if err != nil {
			t.Fatal(err)
		}
		m.daemon = d
		m.mcpSrv = mcp.NewServer(mcp.Config{
			SocketPath:  d.SocketPath(),
			WorkspaceID: "fintech-core",
			Developer:   m.dev,
			Agent:       m.agent,
		})
		go func(dm *daemon.Daemon) { _ = dm.Run(ctx) }(d)
	}

	// Wait until all 4 daemons are connected and see all 4 peers.
	waitAll4 := time.Now().Add(5 * time.Second)
	for time.Now().Before(waitAll4) {
		raw := callMCPTool(t, team[0].mcpSrv, "workspace_pulse", map[string]any{})
		var pulse protocol.PulseResponse
		if json.Unmarshal([]byte(raw), &pulse) == nil && pulse.ServerConnected && len(pulse.ActiveAgents) == 4 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// 3. All 4 agents simultaneously lock 4 DIFFERENT symbols in the SAME file!
	for _, m := range team {
		raw := callMCPTool(t, m.mcpSrv, "acquire_symbol_lock", map[string]any{
			"file_path":   "billing.go",
			"symbol_name": m.fnName,
			"intent":      fmt.Sprintf("%s updating %s", m.dev, m.fnName),
		})
		var acq protocol.AcquireLockResponse
		if err := json.Unmarshal([]byte(raw), &acq); err != nil || !acq.Granted {
			t.Fatalf("%s (%s) failed to lock %s: %s", m.dev, m.agent, m.fnName, raw)
		}
	}

	// 4. Verify Bob CANNOT lock Alice's FuncA while Alice holds it, and sees free/blocking info.
	blockedRaw := callMCPTool(t, team[1].mcpSrv, "acquire_symbol_lock", map[string]any{
		"file_path":   "billing.go",
		"symbol_name": "FuncA",
		"intent":      "try to steal FuncA",
	})
	var blocked protocol.AcquireLockResponse
	if err := json.Unmarshal([]byte(blockedRaw), &blocked); err != nil || blocked.Granted {
		t.Fatalf("expected Bob to be blocked on FuncA, got: %s", blockedRaw)
	}
	if blocked.BlockingLock == nil || blocked.BlockingLock.Developer != "alice" {
		t.Fatalf("expected blocking owner alice, got %+v", blocked.BlockingLock)
	}

	// 5. All 4 agents edit their OWN function locally BEFORE anyone releases!
	for _, m := range team {
		p := filepath.Join(m.dir, "billing.go")
		cur, _ := os.ReadFile(p)
		updated := strings.Replace(string(cur), m.oldVal, m.newVal, 1)
		if err := os.WriteFile(p, []byte(updated), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 6. Release all 4 locks sequentially; peers AST-merge each other's symbol patches without losing local edits!
	for _, m := range team {
		relRaw := callMCPTool(t, m.mcpSrv, "release_symbol_lock", map[string]any{
			"file_path":   "billing.go",
			"symbol_name": m.fnName,
			"summary":     fmt.Sprintf("%s updated %s", m.dev, m.fnName),
		})
		var rel protocol.ReleaseLockResponse
		if err := json.Unmarshal([]byte(relRaw), &rel); err != nil || !rel.Released {
			t.Fatalf("%s release failed: %s", m.dev, relRaw)
		}
		// Give WebSocket broadcast + AST splice a moment to land on peers.
		time.Sleep(80 * time.Millisecond)
	}

	// 7. Verify ALL 4 machines converged with ALL 4 edits intact and ZERO shadow conflicts!
	time.Sleep(150 * time.Millisecond)
	for _, m := range team {
		diskBytes, err := os.ReadFile(filepath.Join(m.dir, "billing.go"))
		if err != nil {
			t.Fatal(err)
		}
		content := string(diskBytes)
		for _, expected := range team {
			if !strings.Contains(content, expected.newVal) {
				t.Fatalf("machine %s (%s) missing %s's edit (%s)!\nActual file:\n%s",
					m.dev, m.agent, expected.dev, expected.newVal, content)
			}
		}

		pulseRaw := callMCPTool(t, m.mcpSrv, "workspace_pulse", map[string]any{})
		var pulse protocol.PulseResponse
		_ = json.Unmarshal([]byte(pulseRaw), &pulse)
		if len(pulse.ShadowConflicts) != 0 {
			t.Fatalf("machine %s had unexpected shadow conflicts: %+v", m.dev, pulse.ShadowConflicts)
		}
	}
}

func callMCPTool(t *testing.T, srv *mcp.Server, name string, args map[string]any) string {
	t.Helper()
	req := map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      name,
			"arguments": args,
		},
	}
	reqBytes, _ := json.Marshal(req)
	reqBytes = append(reqBytes, '\n')

	var out bytes.Buffer
	if err := srv.ServeStdio(context.Background(), bytes.NewReader(reqBytes), &out); err != nil {
		t.Fatalf("ServeStdio failed: %v", err)
	}
	var resp struct {
		Result struct {
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal MCP response: %v (raw=%s)", err, out.String())
	}
	if len(resp.Result.Content) == 0 {
		t.Fatalf("empty MCP content for tool %s", name)
	}
	return resp.Result.Content[0].Text
}

func TestZeroCodePrivacyModeNeverLeaksSourceCode(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	silentLog := log.New(io.Discard, "", 0)

	// Default server config: AllowCodeSync is FALSE (Zero-Code / Metadata-Only).
	srv := server.New(server.Config{
		ListenAddr: "127.0.0.1:0",
		Logger:     silentLog,
	})
	go func() { _ = srv.Start(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for strings.HasSuffix(srv.Addr(), ":0") && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	wsURL := "ws://" + srv.Addr() + "/ws"

	dirA := t.TempDir()
	dirB := t.TempDir()
	secretCode := "package vault\nconst SUPER_SECRET_KEY = \"sk-live-999999\"\nfunc Sign() string { return SUPER_SECRET_KEY }\n"
	_ = os.WriteFile(filepath.Join(dirA, "vault.go"), []byte(secretCode), 0o644)
	_ = os.WriteFile(filepath.Join(dirB, "vault.go"), []byte("package vault\nfunc Sign() string { return \"\" }\n"), 0o644)

	// Default daemon config: SyncCode is FALSE.
	dA, _ := daemon.New(daemon.Config{
		WorkspaceRoot: dirA, WorkspaceID: "ws-private-hash", Developer: "alice", Agent: "claude-code",
		ServerURL: wsURL, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("as-priv-a-%d.sock", time.Now().UnixNano())), Logger: silentLog,
	})
	dB, _ := daemon.New(daemon.Config{
		WorkspaceRoot: dirB, WorkspaceID: "ws-private-hash", Developer: "bob", Agent: "cursor",
		ServerURL: wsURL, SocketPath: filepath.Join(os.TempDir(), fmt.Sprintf("as-priv-b-%d.sock", time.Now().UnixNano())), Logger: silentLog,
	})
	go func() { _ = dA.Run(ctx) }()
	go func() { _ = dB.Run(ctx) }()

	mcpA := mcp.NewServer(mcp.Config{SocketPath: dA.SocketPath(), WorkspaceID: "ws-private-hash", Developer: "alice", Agent: "claude-code"})
	mcpB := mcp.NewServer(mcp.Config{SocketPath: dB.SocketPath(), WorkspaceID: "ws-private-hash", Developer: "bob", Agent: "cursor"})

	dl := time.Now().Add(4 * time.Second)
	for time.Now().Before(dl) {
		raw := callMCPTool(t, mcpA, "workspace_pulse", map[string]any{})
		var p protocol.PulseResponse
		if json.Unmarshal([]byte(raw), &p) == nil && p.ServerConnected && len(p.ActiveAgents) == 2 {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}

	// Alice locks & releases Sign with an intent summary.
	_ = callMCPTool(t, mcpA, "acquire_symbol_lock", map[string]any{
		"file_path": "vault.go", "symbol_name": "Sign", "intent": "update signature algorithm",
	})
	_ = callMCPTool(t, mcpA, "release_symbol_lock", map[string]any{
		"file_path": "vault.go", "symbol_name": "Sign", "summary": "Switched Sign to HMAC-SHA256",
	})

	time.Sleep(100 * time.Millisecond)

	// Bob pulls peer context: MUST see Alice's summary, MUST NOT contain any source code or secret!
	ctxRaw := callMCPTool(t, mcpB, "pull_peer_context", map[string]any{"file_path": "vault.go"})
	if strings.Contains(ctxRaw, "SUPER_SECRET_KEY") || strings.Contains(ctxRaw, "sk-live-999999") {
		t.Fatalf("PRIVACY BREACH: source code leaked through zero-code server!\n%s", ctxRaw)
	}
	if !strings.Contains(ctxRaw, "Switched Sign to HMAC-SHA256") {
		t.Fatalf("expected Alice's intent summary in peer context, got:\n%s", ctxRaw)
	}
}

func TestShadowPatcherSafeRemoteDeleteAndTrashBackup(t *testing.T) {
	ws := t.TempDir()
	guard := daemon.NewLoopGuard(5 * time.Second)
	sp := daemon.NewShadowPatcher(ws, guard)

	base := []byte("package demo\nfunc Old() {}\n")
	p := filepath.Join(ws, "old.go")
	if err := os.WriteFile(p, base, 0o644); err != nil {
		t.Fatal(err)
	}
	sp.RecordSnapshot("old.go", base)

	// Local developer made uncommitted edits before remote deleted old.go.
	localWIP := []byte("package demo\nfunc Old() { /* important wip */ }\n")
	_ = os.WriteFile(p, localWIP, 0o644)

	applied, _, _, err := sp.ApplyRemotePatch(protocol.PatchRecord{
		FilePath: "old.go",
		Deleted:  true,
	})
	if err != nil || !applied {
		t.Fatalf("expected remote delete applied, got applied=%v err=%v", applied, err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatalf("expected old.go to be removed from workspace")
	}
	trashPath := filepath.Join(ws, ".agentsync", "trash", "old.go.bak")
	bak, err := os.ReadFile(trashPath)
	if err != nil || string(bak) != string(localWIP) {
		t.Fatalf("expected uncommitted local edits backed up to %s, got err=%v", trashPath, err)
	}
}
