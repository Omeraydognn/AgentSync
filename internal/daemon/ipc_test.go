package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

func TestOneDaemonPerWorkspace(t *testing.T) {
	echo := func(_ context.Context, req protocol.Envelope) protocol.Envelope { return req }
	path, other := DefaultSocketPath(t.TempDir()), DefaultSocketPath(t.TempDir())
	if network, _ := parseIPCAddress(path); network != "unix" {
		t.Fatalf("%s is reachable by other users of this computer", path)
	}
	listen := func(path string) *IPCServer {
		t.Helper()
		s := NewIPCServer(path, echo)
		if err := s.Listen(); err != nil {
			t.Fatal(err)
		}
		go func() { _ = s.Serve(context.Background()) }()
		t.Cleanup(s.Close)
		return s
	}
	first := listen(path)
	listen(other) // another project is not in the way

	if err := NewIPCServer(path, echo).Listen(); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("second daemon: %v", err)
	}
	// The refused daemon must not have damaged the first one's socket.
	req, _ := protocol.NewEnvelope(protocol.MsgStatusReq, "id", "", "t", nil, nil)
	if resp, err := NewIPCClient(path).Call(context.Background(), req); err != nil || resp.RequestID != "id" {
		t.Fatalf("%+v, %v", resp, err)
	}
	first.Close()
	listen(path)
}
