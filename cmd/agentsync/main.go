package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/ast"
	"github.com/Omeraydognn/AgentSync/internal/daemon"
	"github.com/Omeraydognn/AgentSync/internal/mcp"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
	"github.com/Omeraydognn/AgentSync/internal/server"
	"github.com/Omeraydognn/AgentSync/pkg/agents"
	_ "github.com/Omeraydognn/AgentSync/pkg/languages"
)

// version is overridden by release builds with -ldflags "-X main.version=...".
var version = "1.5.0"

const defaultPublicServerURL = "wss://agentsync-server.onrender.com/ws"

type projectConfig struct {
	WorkspaceID string `json:"workspace_id"`
	InviteCode  string `json:"invite_code,omitempty"`
	ServerURL   string `json:"server_url"`
	AuthToken   string `json:"auth_token,omitempty"`
	E2EEKey     string `json:"e2ee_key,omitempty"`
	BranchScope *bool  `json:"branch_scope,omitempty"`
	SyncCode    *bool  `json:"sync_code,omitempty"`
	Developer   string `json:"developer,omitempty"`
	Activity    bool   `json:"share_activity,omitempty"`
}

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	subcmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch subcmd {
	case "create":
		err = runCreate(args)
	case "join":
		err = runJoin(args)
	case "code":
		err = runCode(args)
	case "init":
		err = runInit(args)
	case "daemon":
		err = runDaemon(args)
	case "mcp":
		err = runMCP(args)
	case "server":
		err = runServer(args)
	case "status":
		err = runStatus(args)
	case "stop":
		err = runStop(args)
	case "logs":
		err = runLogs(args)
	case "unlock":
		err = runUnlock(args)
	case "map":
		err = runMap(args)
	case "activity":
		err = runActivity(args)
	case "hook":
		runHook(args) // never fails: it must not disturb the agent that calls it
	case "doctor":
		err = runDoctor(args)
	case "version", "--version", "-v":
		fmt.Printf("agentsync %s\n  languages (%d): %s\n  agents (%d):    %s\n",
			version,
			len(ast.SupportedLanguages()), strings.Join(ast.SupportedLanguages(), ", "),
			len(agents.All()), availableAgentNames(),
		)
		return
	case "help", "-h", "--help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", subcmd)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`AgentSync — Distributed Real-Time Coordination for AI Coding Agents

Usage:
  agentsync <command> [flags]

Commands:
  create    Create a new encrypted team room & print a shareable Invite Code (for team lead)
  join      Join a team's encrypted room using an Invite Code: agentsync join <CODE>
  code      Show this project's current Invite Code and copy-pasteable join command
  init      Detect AI agents and configure MCP + coordination rules in this repo
  daemon    Run the sync daemon in the foreground (init and the MCP server start it for you)
  mcp       Start the MCP JSON-RPC 2.0 server over stdio (launched by AI agents)
  server    Start the Central Coordination Server (WebSocket lock hub, dashboard, Prometheus metrics)
  status    Show live status of the local daemon, peers, locks, AST merges, and shadow conflicts
  map       Open the live team map in the browser: who works on which file right now
  activity  Show teammates what your AI agent is doing: agentsync activity on | off | status
  stop      Gracefully stop the background daemon for this workspace (macOS, Linux, Windows)
  logs      Show recent background daemon logs (.agentsync/daemon.log)
  unlock    Force-release stuck locks owned by this machine
  doctor    Run full health diagnostics (config, daemon, server, git branch, languages, agents)
  version   Print version, supported Tree-sitter languages, and supported AI agents

Run 'agentsync <command> -h' for command-specific flags.
`)
}

func runCreate(args []string) error {
	// `agentsync create` always generates a brand-new cryptographic Invite Code.
	return runInit(append([]string{"--new-code"}, args...))
}

func runJoin(args []string) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return fmt.Errorf("usage: agentsync join <INVITE_CODE> [flags]\nExample: agentsync join ASYNC-7K4M-9P2X-Q8R3-T5V2")
	}
	code := args[0]
	rest := args[1:]
	return runInit(append([]string{"--code", code}, rest...))
}

func runCode(args []string) error {
	fs := flag.NewFlagSet("code", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	if err := fs.Parse(args); err != nil {
		return err
	}
	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	cfg := loadProjectConfig(absDir)
	if cfg.InviteCode == "" {
		return fmt.Errorf("no invite code configured in %s — run `agentsync create` or `agentsync join <CODE>`", absDir)
	}
	fmt.Printf("Team Invite Code:  %s\n", cfg.InviteCode)
	fmt.Printf("Encrypted Room ID: %s\n\n", cfg.WorkspaceID)
	fmt.Println("Teammates can join with ONE command:")
	fmt.Printf("  agentsync join %s\n", joinArgs(cfg))
	fmt.Println("\nOr install + join in one line (macOS/Linux):")
	fmt.Printf("  curl -fsSL https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.sh | bash -s -- %s\n", joinArgs(cfg))
	return nil
}

// joinArgs returns what a teammate has to type after `agentsync join`.
func joinArgs(cfg projectConfig) string {
	args := cfg.InviteCode
	if cfg.ServerURL != "" && cfg.ServerURL != defaultPublicServerURL {
		args += " --server " + cfg.ServerURL
	}
	if cfg.AuthToken != "" {
		args += " --token <SERVER_TOKEN>"
	}
	if cfg.E2EEKey != "" {
		args += " --key <PASSPHRASE>"
	}
	return args
}

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	workspaceID := fs.String("workspace", "", "Workspace identifier (auto-derived from Invite Code if omitted)")
	inviteCode := fs.String("code", "", "Team Invite Code to join an existing encrypted room (e.g. ASYNC-XXXX-XXXX-XXXX-XXXX)")
	newCode := fs.Bool("new-code", false, "Generate a brand-new random Team Invite Code")
	serverURL := fs.String("server", defaultPublicServerURL, "Central coordination server URL")
	token := fs.String("token", os.Getenv("AGENTSYNC_TOKEN"), "Optional shared authentication token (for private servers)")
	e2eeKey := fs.String("key", os.Getenv("AGENTSYNC_KEY"), "Extra team passphrase mixed into the encryption key; every teammate needs the same one")
	branchScope := fs.Bool("branch-scope", true, "Scope workspace by active git branch to prevent cross-branch coordination overlap")
	syncCode := fs.Bool("sync-code", false, "Opt-in plaintext code sync for private LAN servers (default false: uses AES-256-GCM E2EE)")
	agentList := fs.String("agents", "", "Comma-separated agents to configure (e.g. antigravity,claude,cursor,copilot,windsurf,codex,gemini,cline,roo,aider,opencode or 'all')")
	binPath := fs.String("binary", "", "Path to agentsync binary written into MCP configs (auto-detected if empty)")
	localOnly := fs.Bool("local-only", false, "Only write workspace-local configs (do not update global ~/.gemini/antigravity or ~/.codex configs)")
	developer := fs.String("developer", "", "Name shown to teammates (default: your login name)")
	noStart := fs.Bool("no-start", false, "Do not auto-start the background daemon after init")
	if err := fs.Parse(args); err != nil {
		return err
	}

	resolvedBin := strings.TrimSpace(*binPath)
	if resolvedBin == "" {
		if p, err := exec.LookPath("agentsync"); err == nil {
			resolvedBin = p
		} else if exe, err := os.Executable(); err == nil {
			resolvedBin = exe
		} else {
			resolvedBin = "agentsync"
		}
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}

	existingCfg := loadProjectConfig(absDir)
	// Running init again keeps every setting that is not given on the command line. Otherwise
	// a team with a private server would silently end up on the public one.
	given := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })
	if !given["server"] && existingCfg.ServerURL != "" {
		*serverURL = existingCfg.ServerURL
	}
	if *token == "" && !given["token"] && *serverURL == existingCfg.ServerURL {
		*token = existingCfg.AuthToken
	}
	sameRoom := !*newCode && (*inviteCode == "" || strings.EqualFold(strings.TrimSpace(*inviteCode), existingCfg.InviteCode))
	if *e2eeKey == "" && !given["key"] && sameRoom {
		*e2eeKey = existingCfg.E2EEKey
	}
	if !given["branch-scope"] && existingCfg.BranchScope != nil {
		*branchScope = *existingCfg.BranchScope
	}
	if !given["sync-code"] && existingCfg.SyncCode != nil {
		*syncCode = *existingCfg.SyncCode
	}
	code := strings.TrimSpace(*inviteCode)
	if *newCode {
		generated, genErr := protocol.GenerateInviteCode()
		if genErr != nil {
			return genErr
		}
		code = generated
	} else if code == "" {
		if existingCfg.InviteCode != "" {
			code = existingCfg.InviteCode
		} else if *workspaceID == "" {
			generated, genErr := protocol.GenerateInviteCode()
			if genErr != nil {
				return genErr
			}
			code = generated
		}
	}

	wsID := *workspaceID
	if code != "" {
		normCode, normErr := protocol.NormalizeInviteCode(code)
		if normErr != nil {
			return normErr
		}
		code = normCode
		roomID, _, derErr := protocol.DeriveFromInviteCode(code)
		if derErr != nil {
			return derErr
		}
		if wsID == "" {
			wsID = roomID
		}
	} else if wsID == "" {
		wsID = protocol.DeriveWorkspaceID(absDir)
	}
	normServerURL := normalizeServerURL(*serverURL)

	if err := daemon.PrepareStateDir(absDir); err != nil {
		return err
	}
	bs := *branchScope
	sc := *syncCode
	projCfg := projectConfig{
		WorkspaceID: wsID,
		InviteCode:  code,
		ServerURL:   normServerURL,
		AuthToken:   *token,
		E2EEKey:     *e2eeKey,
		BranchScope: &bs,
		SyncCode:    &sc,
		Developer:   firstNonEmpty(*developer, existingCfg.Developer, os.Getenv("USER"), os.Getenv("USERNAME")),
		Activity:    existingCfg.Activity && sameRoom, // a new team has to be agreed to again
	}
	if err := saveProjectConfig(absDir, projCfg); err != nil {
		return err
	}
	if existingCfg.Activity {
		if _, err := agents.SetClaudeActivityHooks(absDir, resolvedBin, projCfg.Activity); err != nil {
			return err
		}
	}

	opts := agents.InitOptions{
		BinaryPath:   resolvedBin,
		WorkspaceID:  wsID,
		ServerURL:    normServerURL,
		GlobalConfig: !*localOnly,
	}

	var selected []agents.Adapter
	if strings.TrimSpace(*agentList) != "" {
		if strings.EqualFold(strings.TrimSpace(*agentList), "all") {
			selected = agents.All()
		} else {
			for _, raw := range strings.Split(*agentList, ",") {
				name := strings.TrimSpace(raw)
				if name == "" {
					continue
				}
				a, ok := agents.Get(name)
				if !ok {
					return fmt.Errorf("unknown agent adapter %q (available: %s)", name, availableAgentNames())
				}
				selected = append(selected, a)
			}
		}
	} else {
		for _, a := range agents.All() {
			if a.Detect(absDir) {
				selected = append(selected, a)
			}
		}
		if len(selected) == 0 {
			for _, def := range []string{"claude", "cursor", "copilot"} {
				if a, ok := agents.Get(def); ok {
					selected = append(selected, a)
				}
			}
		}
	}

	branch := protocol.DetectGitBranch(absDir)
	privacyMode := "E2EE AES-256-GCM (live AST code sync — server NEVER sees plaintext code)"
	if *syncCode {
		privacyMode = "Plaintext Code-Sync enabled (private server mode)"
	} else if code == "" && *e2eeKey == "" && protocol.GitRemoteOrigin(absDir) != "" {
		privacyMode = "WEAK: the key is derived from the git remote URL, which others may know. Use an invite code or --key"
	} else if code == "" && *e2eeKey == "" {
		privacyMode = "Metadata-only (add a git remote or --key to enable E2EE live sync)"
	}
	fmt.Printf("AgentSync v%s initialized for workspace %q (%s)\n", version, wsID, absDir)
	fmt.Printf("  Server URL:   %s\n", normServerURL)
	fmt.Printf("  Privacy Mode: %s\n", privacyMode)
	if branch != "" {
		fmt.Printf("  Git Branch:   %s (branch-scope=%v)\n", branch, *branchScope)
	}
	fmt.Printf("  Config:       .agentsync/config.json\n\n")

	for _, a := range selected {
		res, err := a.Configure(absDir, opts)
		if err != nil {
			return fmt.Errorf("configure %s: %w", a.Name(), err)
		}
		fmt.Printf("  [ok] %-24s -> %s\n", res.DisplayName, strings.Join(res.FilesUpdated, ", "))
	}

	// Always ensure universal AGENTS.md exists for cross-agent compatibility.
	_ = agents.UpsertRuleFile(filepath.Join(absDir, "AGENTS.md"))

	// Restart a running daemon so that it picks up the new settings.
	var startErr error
	if !*noStart {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		_ = daemon.Stop(ctx, daemon.DefaultSocketPath(absDir)) // fails if none is running
		cancel()
		if err := daemon.SpawnBackground(absDir); err != nil {
			startErr = fmt.Errorf("could not start the background daemon: %w", err)
		} else {
			startErr = reportStart(absDir, 25*time.Second)
		}
	}

	if code != "" {
		fmt.Println("\n============================================================")
		fmt.Printf("  TEAM INVITE CODE:  %s\n", code)
		fmt.Println("============================================================")
		fmt.Println("  Share this code privately with your teammates (Slack/Discord).")
		fmt.Println("  Each teammate joins this encrypted room with ONE command:")
		fmt.Printf("    agentsync join %s\n", joinArgs(projCfg))
	}
	if startErr != nil {
		return startErr
	}
	fmt.Println("\nDone! Open any AI coding agent (Antigravity / Claude Code / Codex / Cursor / Windsurf / Copilot)")
	fmt.Println("and start coding. Check the connection at any time with: agentsync status")
	return nil
}

// reportStart waits until the daemon that was just started answers and is connected, and says
// what came of it. Only a daemon that does not run is an error; without the server, work
// continues offline.
func reportStart(absDir string, patience time.Duration) error {
	client := daemon.NewIPCClient(daemon.DefaultSocketPath(absDir))
	req, _ := protocol.NewEnvelope(protocol.MsgStatusReq, "cli-init", "", "cli", nil, nil)
	start := time.Now()
	running, waiting := false, false
	var st protocol.StatusResponse
	var failingSince time.Time
	for time.Since(start) < patience {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		resp, err := client.Call(ctx, req)
		cancel()
		if err == nil && resp.DecodePayload(&st) == nil {
			if !running {
				running = true
				fmt.Printf("\n  [ok] Background daemon is running (log: .agentsync/daemon.log)\n")
			}
			if st.ServerConnected {
				fmt.Printf("  [ok] Connected to %s\n", st.ServerURL)
				if st.Warning != "" {
					fmt.Printf("  [warn] %s\n", st.Warning)
				}
				return nil
			}
			if st.LastError == "" {
				failingSince = time.Time{}
			} else if failingSince.IsZero() {
				failingSince = time.Now()
			} else if time.Since(failingSince) > 4*time.Second {
				break // it answers, but not the way we need
			}
			if !waiting && time.Since(start) > 2*time.Second {
				waiting = true
				fmt.Println("  Waiting for the server; a free server that was asleep needs up to a minute to wake up...")
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !running {
		return fmt.Errorf("the background daemon does not answer; see %s", daemon.LogPath(absDir))
	}
	fmt.Printf("  [warn] NOT connected to %s yet. Nothing is shared until it is; the daemon keeps trying.\n", st.ServerURL)
	if st.LastError != "" {
		fmt.Printf("         %s\n", st.LastError)
	}
	fmt.Println("         Check again with: agentsync status")
	return nil
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	workspaceID := fs.String("workspace", "", "Workspace ID (overrides .agentsync/config.json)")
	serverURL := fs.String("server", "", "Central server WebSocket URL (overrides .agentsync/config.json)")
	token := fs.String("token", os.Getenv("AGENTSYNC_TOKEN"), "Auth token (overrides .agentsync/config.json)")
	e2eeKey := fs.String("key", os.Getenv("AGENTSYNC_KEY"), "Extra team passphrase (overrides .agentsync/config.json)")
	branchScope := fs.Bool("branch-scope", true, "Scope workspace by active git branch")
	syncCode := fs.Bool("sync-code", false, "Opt-in plaintext code sync (default false: uses AES-256-GCM E2EE)")
	developer := fs.String("developer", "", "Developer display name")
	agentName := fs.String("agent", "local-agent", "Default AI agent label")
	socketPath := fs.String("socket", "", "Custom local IPC socket path")
	logFile := fs.String("log-file", "", "Write logs to this file (rotated at 5 MB) instead of stderr")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	projCfg := loadProjectConfig(absDir)

	wsID := firstNonEmpty(*workspaceID, projCfg.WorkspaceID, protocol.DeriveWorkspaceID(absDir))
	srvURL := normalizeServerURL(firstNonEmpty(*serverURL, projCfg.ServerURL, defaultPublicServerURL))
	authTok := firstNonEmpty(*token, projCfg.AuthToken)
	encKey := firstNonEmpty(*e2eeKey, projCfg.E2EEKey)
	dev := firstNonEmpty(*developer, projCfg.Developer, os.Getenv("USER"), os.Getenv("USERNAME"), "developer")

	useBranchScope := *branchScope
	if projCfg.BranchScope != nil {
		useBranchScope = *projCfg.BranchScope
	}
	useSyncCode := *syncCode
	if projCfg.SyncCode != nil && !*syncCode {
		useSyncCode = *projCfg.SyncCode
	}

	var logOut io.Writer = os.Stderr
	if *logFile != "" {
		if logOut, err = daemon.OpenRotatingLog(*logFile); err != nil {
			return err
		}
	}
	d, err := daemon.New(daemon.Config{
		Version:       version,
		WorkspaceRoot: absDir,
		WorkspaceID:   wsID,
		InviteCode:    projCfg.InviteCode,
		BranchScope:   useBranchScope,
		SyncCode:      useSyncCode,
		ShareActivity: projCfg.Activity,
		E2EEKey:       encKey,
		Developer:     dev,
		Agent:         *agentName,
		ServerURL:     srvURL,
		AuthToken:     authTok,
		SocketPath:    *socketPath,
		Logger:        log.New(logOut, "", log.LstdFlags),
	})
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return d.Run(ctx)
}

func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	workspaceID := fs.String("workspace", "", "Workspace ID")
	socketPath := fs.String("socket", "", "Local daemon IPC socket path")
	developer := fs.String("developer", "", "Developer display name")
	agentName := fs.String("agent", "", "AI agent name (e.g. claude-code, cursor)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	projCfg := loadProjectConfig(absDir)
	sock := *socketPath
	if sock == "" {
		sock = daemon.DefaultSocketPath(absDir)
	}

	srv := mcp.NewServer(mcp.Config{
		SocketPath:    sock,
		WorkspaceRoot: absDir,
		WorkspaceID:   firstNonEmpty(*workspaceID, projCfg.WorkspaceID, protocol.DeriveWorkspaceID(absDir)),
		Developer:     firstNonEmpty(*developer, projCfg.Developer, os.Getenv("USER")),
		Agent:         *agentName,
		AutoStart:     true,
		Version:       version,
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return srv.ServeStdio(ctx, os.Stdin, os.Stdout)
}

func runServer(args []string) error {
	defaultListen := ":8765"
	if p := strings.TrimSpace(os.Getenv("PORT")); p != "" {
		defaultListen = ":" + p
	}
	fs := flag.NewFlagSet("server", flag.ExitOnError)
	listenAddr := fs.String("listen", defaultListen, "Address to listen on (defaults to :$PORT or :8765)")
	token := fs.String("token", os.Getenv("AGENTSYNC_TOKEN"), "Optional shared bearer token for private deployments")
	allowCodeSync := fs.Bool("allow-code-sync", os.Getenv("AGENTSYNC_ALLOW_CODE_SYNC") == "true", "Allow relaying raw code/diffs (default false: Zero-Code privacy mode)")
	ttl := fs.Duration("ttl", server.DefaultLockTTL, "Default distributed lock TTL")
	historyMB := fs.Int("history-mb", server.DefaultHistoryBudget>>20, "Memory for replaying missed changes to reconnecting clients, all rooms together (MiB)")
	maxConns := fs.Int("max-conns", 10000, "Maximum concurrent WebSocket connections")
	perIP := fs.Int("max-conns-per-ip", 200, "Maximum connections per IP address for clients without the token (0 = no limit)")
	ipHeader := fs.String("client-ip-header", os.Getenv("AGENTSYNC_CLIENT_IP_HEADER"), "Header in which your reverse proxy passes the client address, e.g. X-Forwarded-For")
	if err := fs.Parse(args); err != nil {
		return err
	}

	srv := server.New(server.Config{
		ListenAddr:     *listenAddr,
		AuthToken:      *token,
		AllowCodeSync:  *allowCodeSync,
		DefaultTTL:     *ttl,
		MaxConnections: *maxConns,
		MaxConnsPerIP:  *perIP,
		ClientIPHeader: *ipHeader,
		HistoryBytes:   *historyMB << 20,
		Version:        version,
		Logger:         log.New(os.Stderr, "", log.LstdFlags),
	})

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	return srv.Start(ctx)
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	socketPath := fs.String("socket", "", "Local daemon IPC socket path")
	asJSON := fs.Bool("json", false, "Print status as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	sock := *socketPath
	if sock == "" {
		sock = daemon.DefaultSocketPath(absDir)
	}

	client := daemon.NewIPCClient(sock)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, _ := protocol.NewEnvelope(protocol.MsgStatusReq, "cli-status", "", "cli", nil, nil)
	resp, err := client.Call(ctx, req)
	if err != nil {
		if *asJSON {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"running": false, "error": err.Error()})
			return nil
		}
		fmt.Printf("AgentSync Daemon: STOPPED (%v)\n", err)
		return nil
	}

	var st protocol.StatusResponse
	if err := resp.DecodePayload(&st); err != nil {
		return err
	}

	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	}

	connState := "DISCONNECTED (offline mode)"
	if st.ServerConnected {
		connState = "CONNECTED"
	}
	fmt.Printf("AgentSync Daemon: RUNNING (uptime %ds)\n", st.UptimeSeconds)
	fmt.Printf("  Workspace:  %s (%s)\n", st.WorkspaceID, st.WorkspaceRoot)
	if st.GitBranch != "" {
		fmt.Printf("  Git Branch: %s\n", st.GitBranch)
	}
	fmt.Printf("  Node:       %s (%s / %s)\n", st.NodeID, st.Developer, st.Agent)
	fmt.Printf("  Server:     %s [%s]\n", st.ServerURL, connState)
	fmt.Printf("  IPC Socket: %s\n", st.SocketPath)
	if st.Version != version {
		fmt.Printf("  Version:    daemon is %q but this command is %s; run `agentsync stop`, then `agentsync init`\n", st.Version, version)
	}
	if st.PendingChanges > 0 {
		fmt.Printf("  Unsent:     %d change(s) waiting to be delivered\n", st.PendingChanges)
	}
	if st.LastError != "" {
		fmt.Printf("  Last error: %s\n", st.LastError)
	}
	if st.Warning != "" {
		fmt.Printf("  WARNING:    %s\n", st.Warning)
	}
	fmt.Printf("  Peers:      %d | Active Locks: %d | Merges: %d | Shadow Conflicts: %d\n",
		st.TotalPeers, len(st.ActiveLocks), st.ASTMergeCount, len(st.ShadowConflicts))

	if len(st.ActiveLocks) > 0 {
		fmt.Println("\nActive Locks:")
		now := time.Now().UTC()
		for _, l := range st.ActiveLocks {
			fmt.Printf("  - %s::%s  [%s / %s]  intent=%q  (%ds left)\n",
				l.FilePath, l.SymbolName, l.Developer, l.Agent, l.Intent, l.RemainingSeconds(now))
		}
	}
	if len(st.ShadowConflicts) > 0 {
		fmt.Println("\nShadow Conflicts (remote patches held in shadow buffer):")
		for _, c := range st.ShadowConflicts {
			fmt.Printf("  ! %s (from %s/%s): %s -> %s\n",
				c.FilePath, c.RemoteDeveloper, c.RemoteAgent, c.RemoteSummary, c.ShadowPath)
		}
	}
	return nil
}

func runUnlock(args []string) error {
	fs := flag.NewFlagSet("unlock", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	filePath := fs.String("file", "", "Optional specific file path to unlock")
	symbolName := fs.String("symbol", "", "Optional specific symbol name to unlock")
	socketPath := fs.String("socket", "", "Local daemon IPC socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	sock := *socketPath
	if sock == "" {
		sock = daemon.DefaultSocketPath(absDir)
	}

	client := daemon.NewIPCClient(sock)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	req, _ := protocol.NewEnvelope(protocol.MsgForceUnlock, "cli-unlock", "", "cli", nil, protocol.ForceUnlockRequest{
		FilePath:   *filePath,
		SymbolName: *symbolName,
		AllOwned:   *filePath == "",
	})
	resp, err := client.Call(ctx, req)
	if err != nil {
		return err
	}
	var out protocol.ForceUnlockResponse
	if err := resp.DecodePayload(&out); err != nil {
		return err
	}
	fmt.Println(out.Message)
	return nil
}

func runStop(args []string) error {
	fs := flag.NewFlagSet("stop", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	socketPath := fs.String("socket", "", "Local daemon IPC socket path")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	sock := *socketPath
	if sock == "" {
		sock = daemon.DefaultSocketPath(absDir)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	if err := daemon.Stop(ctx, sock); err != nil {
		fmt.Printf("AgentSync daemon was not stopped: %v\n", err)
		return nil
	}
	fmt.Println("AgentSync daemon stopped.")
	return nil
}

func runLogs(args []string) error {
	fs := flag.NewFlagSet("logs", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	lines := fs.Int("lines", 50, "Number of recent log lines to print")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	logPath := filepath.Join(absDir, ".agentsync", "daemon.log")
	data, err := os.ReadFile(logPath)
	if err != nil {
		return fmt.Errorf("read %s: %w (hint: daemon may not have started yet)", logPath, err)
	}
	all := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	start := 0
	if *lines > 0 && len(all) > *lines {
		start = len(all) - *lines
	}
	for _, line := range all[start:] {
		fmt.Println(line)
	}
	return nil
}

func runDoctor(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	if err := fs.Parse(args); err != nil {
		return err
	}

	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}

	fmt.Printf("AgentSync Doctor (v%s)\n", version)
	fmt.Printf("  [ok]   Tree-sitter AST languages (%d): %s\n",
		len(ast.SupportedLanguages()), strings.Join(ast.SupportedLanguages(), ", "))
	fmt.Printf("  [ok]   Supported AI agent adapters (%d): %s\n",
		len(agents.All()), availableAgentNames())

	branch := protocol.DetectGitBranch(absDir)
	if branch != "" {
		fmt.Printf("  [ok]   Git branch detected: %s\n", branch)
	} else {
		fmt.Printf("  [warn] Not a git repository (branch scoping inactive)\n")
	}

	cfgPath := filepath.Join(absDir, ".agentsync", "config.json")
	projCfg := loadProjectConfig(absDir)
	if _, err := os.Stat(cfgPath); err == nil {
		fmt.Printf("  [ok]   Project config found: .agentsync/config.json (workspace=%s, server=%s)\n",
			projCfg.WorkspaceID, projCfg.ServerURL)
	} else {
		fmt.Printf("  [warn] .agentsync/config.json not found — run `agentsync init`\n")
	}

	// Check local daemon IPC.
	sock := daemon.DefaultSocketPath(absDir)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, _ := protocol.NewEnvelope(protocol.MsgStatusReq, "doctor", "", "cli", nil, nil)
	if resp, err := daemon.NewIPCClient(sock).Call(ctx, req); err == nil {
		var st protocol.StatusResponse
		_ = resp.DecodePayload(&st)
		fmt.Printf("  [ok]   Local daemon RUNNING (peers=%d, locks=%d, ast_merges=%d, shadow_conflicts=%d)\n",
			len(st.ActivePeers), len(st.ActiveLocks), st.ASTMergeCount, len(st.ShadowConflicts))
	} else {
		fmt.Printf("  [warn] Local daemon NOT running (%s) — start with `agentsync daemon`\n", sock)
	}

	// Check central server /healthz if configured.
	srvURL := firstNonEmpty(projCfg.ServerURL, "ws://localhost:8765/ws")
	if u, err := url.Parse(srvURL); err == nil && u.Host != "" {
		scheme := "http"
		if u.Scheme == "wss" {
			scheme = "https"
		}
		healthURL := fmt.Sprintf("%s://%s/healthz", scheme, u.Host)
		httpClient := &http.Client{Timeout: 3 * time.Second}
		if resp, err := httpClient.Get(healthURL); err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				fmt.Printf("  [ok]   Central server reachable: %s\n", healthURL)
			} else {
				fmt.Printf("  [warn] Central server returned HTTP %d at %s\n", resp.StatusCode, healthURL)
			}
		} else {
			fmt.Printf("  [warn] Central server unreachable at %s (%v)\n", healthURL, err)
		}
	}

	return nil
}

func loadProjectConfig(absDir string) projectConfig {
	var cfg projectConfig
	b, err := os.ReadFile(filepath.Join(absDir, ".agentsync", "config.json"))
	if err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	return cfg
}

func saveProjectConfig(absDir string, cfg projectConfig) error {
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(absDir, ".agentsync", "config.json")
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		return err
	}
	_ = os.Chmod(path, 0o600) // versions before 1.5 may have left it readable
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// normalizeServerURL lets end users paste plain URLs like "https://agentsync-server.onrender.com"
// or "agentsync-server.onrender.com" and automatically converts them to "wss://.../ws".
func normalizeServerURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		if strings.HasPrefix(s, "localhost") || strings.HasPrefix(s, "127.0.0.1") {
			s = "ws://" + s
		} else {
			s = "wss://" + s
		}
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = "/ws"
	}
	return u.String()
}

func availableAgentNames() string {
	all := agents.All()
	names := make([]string, 0, len(all))
	for _, a := range all {
		names = append(names, a.Name())
	}
	return strings.Join(names, ", ")
}
