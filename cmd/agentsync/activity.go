package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/daemon"
	"github.com/Omeraydognn/AgentSync/internal/hook"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
	"github.com/Omeraydognn/AgentSync/internal/teammap"
	"github.com/Omeraydognn/AgentSync/pkg/agents"
)

// askDaemon sends one request to the daemon of a project and decodes the answer into out,
// which may be nil.
func askDaemon(ctx context.Context, absDir string, typ protocol.MessageType, payload, out any) error {
	req, err := protocol.NewEnvelope(typ, "cli", "", "cli", nil, payload)
	if err != nil {
		return err
	}
	resp, err := daemon.NewIPCClient(daemon.DefaultSocketPath(absDir)).Call(ctx, req)
	if err != nil {
		return err
	}
	if resp.Type == protocol.MsgError {
		var ep protocol.ErrorPayload
		_ = resp.DecodePayload(&ep)
		if ep.Code == "unknown_message" {
			return errors.New("the running daemon is older than this command; run `agentsync stop`, then `agentsync init`")
		}
		return errors.New(ep.Message)
	}
	if out == nil {
		return nil
	}
	return resp.DecodePayload(out)
}

func runActivity(args []string) error {
	const usage = "usage: agentsync activity on | off | status [--dir DIR]"
	if len(args) == 0 {
		return errors.New(usage)
	}
	fs := flag.NewFlagSet("activity", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(absDir, ".agentsync", "config.json")); err != nil {
		return fmt.Errorf("%s is not set up yet; run `agentsync create` or `agentsync join <CODE>` first", absDir)
	}
	cfg := loadProjectConfig(absDir)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	switch args[0] {
	case "status":
		if cfg.Activity {
			fmt.Println("Activity sharing: on. Teammates see which files your Claude Code reads and changes.")
		} else {
			fmt.Println("Activity sharing: off. Turn it on with: agentsync activity on")
		}
		return nil
	case "on", "off":
	default:
		return errors.New(usage)
	}

	on := args[0] == "on"
	var daemonErr error
	tellDaemon := func() error {
		var resp protocol.ActivityShareResponse
		daemonErr = askDaemon(ctx, absDir, protocol.MsgActivityShare, protocol.ActivityShareRequest{On: on}, &resp)
		if daemonErr == nil && resp.Reason != "" {
			return fmt.Errorf("activity cannot be shared: %s", resp.Reason)
		}
		return nil
	}
	if !on {
		_ = tellDaemon() // first of all, whatever happens next
	} else if reason := daemon.ActivityBlocker(cfg.ServerURL, cfg.InviteCode, cfg.E2EEKey); reason != "" {
		return fmt.Errorf("activity cannot be shared: %s", reason)
	}
	bin, err := os.Executable()
	if err != nil {
		return err
	}
	if p, err := exec.LookPath("agentsync"); err == nil && sameFile(p, bin) {
		bin = p // the name in PATH survives an update by a package manager
	}
	file, err := agents.SetClaudeActivityHooks(absDir, bin, on)
	if err != nil {
		return err
	}
	cfg.Activity = on
	if err := saveProjectConfig(absDir, cfg); err != nil {
		return err
	}
	if on {
		if err := tellDaemon(); err != nil { // it runs with other settings than the saved ones
			cfg.Activity = false
			_, undoHooks := agents.SetClaudeActivityHooks(absDir, bin, false)
			return errors.Join(err, undoHooks, saveProjectConfig(absDir, cfg))
		}
		fmt.Println("Activity sharing is ON for this project.")
		fmt.Println("  Teammates see:       file names your Claude Code reads and changes, line counts, and that it searches, runs a command or uses the web")
		fmt.Println("  They never see:      commands, search terms, addresses, prompts, or files that are ignored or outside the project")
		fmt.Println("  The server sees:     nothing of it; it is encrypted with your team's key")
	} else {
		fmt.Println("Activity sharing is OFF for this project.")
	}
	if file != "" {
		fmt.Printf("  Updated: %s\n", file)
	}
	if daemonErr != nil {
		fmt.Printf("  The daemon did not answer (%v); the setting applies when it starts.\n", daemonErr)
	}
	if on {
		fmt.Println("  See your team with: agentsync map")
	}
	return nil
}

func sameFile(a, b string) bool {
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// runHook is called by the AI agent itself after every step. It says nothing and never fails.
func runHook(args []string) {
	if len(args) != 1 || args[0] != "claude" {
		return
	}
	rep, cwd, ok := hook.Claude(os.Stdin, time.Now())
	if !ok {
		return
	}
	dir := os.Getenv("CLAUDE_PROJECT_DIR")
	if !filepath.IsAbs(dir) {
		dir = cwd
	}
	if !filepath.IsAbs(dir) {
		return
	}
	// The agent may have been started in a subdirectory.
	for d := filepath.Clean(dir); ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".agentsync", "config.json")); err == nil {
			dir = d
			break
		}
		if d == filepath.Dir(d) {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = askDaemon(ctx, dir, protocol.MsgActivityReport, rep, nil)
}

func runMap(args []string) error {
	fs := flag.NewFlagSet("map", flag.ExitOnError)
	dir := fs.String("dir", ".", "Project workspace root directory")
	port := fs.Int("port", 0, "Local port (default: any free one)")
	noOpen := fs.Bool("no-open", false, "Print the address instead of opening the browser")
	if err := fs.Parse(args); err != nil {
		return err
	}
	absDir, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	fetch := func(ctx context.Context) (view protocol.TeamView, err error) {
		err = askDaemon(ctx, absDir, protocol.MsgTeamReq, nil, &view)
		return view, err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	first, cancel := context.WithTimeout(ctx, 10*time.Second)
	_, err = fetch(first)
	cancel()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *port))
	if err != nil {
		return err
	}
	srv, err := teammap.New(ln, filepath.Base(absDir), fetch)
	if err != nil {
		return err
	}
	fmt.Printf("Team map: %s\nThe link works on this computer only. Press Ctrl+C to close the map.\n", srv.URL())
	if !*noOpen {
		if err := openBrowser(srv.URL()); err != nil {
			fmt.Println("Could not open the browser; open the link yourself.")
		}
	}
	return srv.Serve(ctx)
}

func openBrowser(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}
