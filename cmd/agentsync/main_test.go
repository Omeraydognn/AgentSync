package main

import (
	"os"
	"runtime"
	"testing"
)

func initProject(t *testing.T, dir string, run func([]string) error, args ...string) projectConfig {
	t.Helper()
	if err := run(append(args, "--dir", dir, "--no-start", "--local-only", "--agents", "claude")); err != nil {
		t.Fatal(err)
	}
	return loadProjectConfig(dir)
}

func TestInitAgainKeepsSettings(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("AGENTSYNC_TOKEN", "")
	t.Setenv("AGENTSYNC_KEY", "")
	dir := t.TempDir()
	first := initProject(t, dir, runCreate, "--server", "ws://10.0.0.5:8765/ws", "--token", "tok", "--key", "pass", "--developer", "ada", "--branch-scope=false")
	again := initProject(t, dir, runInit)
	if again.ServerURL != first.ServerURL || again.AuthToken != "tok" || again.E2EEKey != "pass" ||
		again.InviteCode != first.InviteCode || again.Developer != "ada" || *again.BranchScope {
		t.Fatalf("settings changed:\n%+v\n%+v", first, again)
	}

	// A new room must not inherit the old passphrase, nor another server the old token.
	fresh := initProject(t, dir, runCreate, "--server", "wss://other.example/ws")
	if fresh.InviteCode == first.InviteCode || fresh.E2EEKey != "" || fresh.AuthToken != "" {
		t.Fatalf("leaked settings into a new room: %+v", fresh)
	}

	joined := initProject(t, t.TempDir(), runJoin, first.InviteCode)
	if joined.WorkspaceID != first.WorkspaceID {
		t.Fatalf("joined %s, want %s", joined.WorkspaceID, first.WorkspaceID)
	}
	if err := runJoin([]string{"ASYNC-1234", "--dir", dir, "--no-start"}); err == nil {
		t.Fatal("a mistyped code must be refused")
	}
}

func TestSecretsAreNotWorldReadable(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := t.TempDir()
	initProject(t, dir, runCreate)
	info, err := os.Stat(dir + "/.agentsync/config.json")
	if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0) {
		t.Fatalf("config.json: %v, %v", info.Mode(), err)
	}
	if ignore, _ := os.ReadFile(dir + "/.agentsync/.gitignore"); string(ignore) != "*\n" {
		t.Fatal(".agentsync is not ignored by git")
	}
}
