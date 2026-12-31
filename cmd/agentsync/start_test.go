package main

import (
	"context"
	"io"
	"log"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/daemon"
	"github.com/Omeraydognn/AgentSync/internal/server"
)

func output(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old }()
	f()
	w.Close()
	b, _ := io.ReadAll(r)
	return string(b)
}

func TestReportStartTellsTheTruth(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	quiet := log.New(io.Discard, "", 0)
	dir := t.TempDir()

	if err := reportStart(dir, 300*time.Millisecond); err == nil {
		t.Fatal("no daemon is running, but none was missed")
	}

	run := func(f func(context.Context) error) {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() { defer close(done); _ = f(ctx) }()
		t.Cleanup(func() { cancel(); <-done })
	}
	d, err := daemon.New(daemon.Config{WorkspaceRoot: dir, InviteCode: "ASYNC-7K4M-9P2X-Q8R3-T5V2", ServerURL: "ws://" + addr + "/ws", Logger: quiet})
	if err != nil {
		t.Fatal(err)
	}
	run(d.Run)
	out := output(t, func() { err = reportStart(dir, 2*time.Second) })
	if err != nil || !strings.Contains(out, "daemon is running") || !strings.Contains(out, "NOT connected") {
		t.Fatalf("%v\n%s", err, out)
	}

	run(server.New(server.Config{ListenAddr: addr, Logger: quiet}).Start)
	// The daemon's retry delay has grown by now.
	for i := 0; i < 5 && !strings.Contains(out, "[ok] Connected"); i++ {
		out = output(t, func() { err = reportStart(dir, 10*time.Second) })
	}
	if err != nil || !strings.Contains(out, "[ok] Connected") || strings.Contains(out, "NOT") {
		t.Fatalf("%v\n%s", err, out)
	}
}
