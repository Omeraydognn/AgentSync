package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// DefaultSocketPath returns a deterministic local IPC endpoint for a workspace:
// - macOS / Linux: Unix Domain Socket in a private directory below os.TempDir() (avoids 104-byte path limit)
// - Windows: deterministic loopback TCP endpoint ("tcp://127.0.0.1:<port>")
func DefaultSocketPath(workspaceRoot string) string {
	abs, err := filepath.Abs(workspaceRoot)
	if err != nil {
		abs = workspaceRoot
	}
	sum := sha256.Sum256([]byte(abs))
	if runtime.GOOS == "windows" {
		port := 49152 + int(binary.BigEndian.Uint16(sum[:2])%16000)
		return fmt.Sprintf("tcp://127.0.0.1:%d", port)
	}
	// A private directory: on Linux the temp dir is shared, and another user must not be able
	// to connect to the socket or put a fake one in its place.
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("agentsync-%d", os.Getuid()))
	return filepath.Join(dir, hex.EncodeToString(sum[:6])+".sock")
}

func parseIPCAddress(addr string) (network, target string) {
	if strings.HasPrefix(addr, "tcp://") {
		return "tcp", strings.TrimPrefix(addr, "tcp://")
	}
	return "unix", addr
}

// IPCHandler processes a single local IPC request envelope and returns a response envelope.
type IPCHandler func(ctx context.Context, req protocol.Envelope) protocol.Envelope

// IPCServer listens on a Unix Domain Socket (or loopback TCP on Windows) for local MCP and CLI connections.
type IPCServer struct {
	socketPath string
	handler    IPCHandler
	listener   net.Listener
	unlock     func()
	closeOnce  sync.Once
}

// NewIPCServer creates a new IPCServer at socketPath.
func NewIPCServer(socketPath string, handler IPCHandler) *IPCServer {
	return &IPCServer{
		socketPath: socketPath,
		handler:    handler,
	}
}

// ErrAlreadyRunning is returned when another daemon serves the same workspace.
var ErrAlreadyRunning = errors.New("another agentsync daemon is already running for this workspace")

// Listen binds the IPC endpoint.
func (s *IPCServer) Listen() error {
	network, target := parseIPCAddress(s.socketPath)
	if network == "unix" {
		dir := filepath.Dir(target)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
		if err := checkPrivateDir(dir); err != nil {
			return err
		}
		unlock, err := lockFile(target + ".lock")
		if err != nil {
			return ErrAlreadyRunning
		}
		s.unlock = unlock
		_ = os.Remove(target) // left behind by a crash; we hold the lock, so nobody uses it
	}
	ln, err := net.Listen(network, target)
	if err != nil {
		if s.unlock != nil {
			s.unlock()
		}
		if network == "tcp" {
			return fmt.Errorf("%w (listen %s: %v)", ErrAlreadyRunning, target, err)
		}
		return fmt.Errorf("listen %s %s: %w", network, target, err)
	}
	if network == "unix" {
		_ = os.Chmod(target, 0o600)
	}
	s.listener = ln
	return nil
}

// StopListening refuses further connections but still keeps other daemons out.
func (s *IPCServer) StopListening() {
	s.closeOnce.Do(func() { _ = s.listener.Close() }) // also removes a unix socket
}

// Close stops listening and lets another daemon take over the workspace.
func (s *IPCServer) Close() {
	s.StopListening()
	if s.unlock != nil {
		s.unlock()
		s.unlock = nil
	}
}

// Stop asks the daemon behind socketPath to shut down and waits until it is gone, so that a
// new one can take its place. It returns an error if no daemon answered.
func Stop(ctx context.Context, socketPath string) error {
	req, err := protocol.NewEnvelope(protocol.MsgShutdown, "stop", "", "cli", nil, nil)
	if err != nil {
		return err
	}
	if _, err := NewIPCClient(socketPath).Call(ctx, req); err != nil {
		return err
	}
	for ctx.Err() == nil {
		probe := NewIPCServer(socketPath, nil)
		if err := probe.Listen(); err == nil {
			probe.Close()
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return errors.New("the daemon is still shutting down")
}

// stopLegacyDaemon ends a daemon of version 1.4 or older for the same workspace. It used
// another socket path, so it would go on working alongside this one after an upgrade.
func stopLegacyDaemon(workspaceRoot string) {
	network, target := parseIPCAddress(DefaultSocketPath(workspaceRoot))
	if network != "unix" {
		return
	}
	legacy := filepath.Join(os.TempDir(), "agentsync-"+filepath.Base(target))
	if _, err := os.Lstat(legacy); err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if req, err := protocol.NewEnvelope(protocol.MsgShutdown, "upgrade", "", "cli", nil, nil); err == nil {
		_, _ = NewIPCClient(legacy).Call(ctx, req)
	}
}

// Serve handles requests until Close is called.
func (s *IPCServer) Serve(ctx context.Context) error {
	for {
		conn, err := s.listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			// For example, out of file descriptors: wait instead of dying.
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(100 * time.Millisecond):
				continue
			}
		}
		go s.serveConn(ctx, conn)
	}
}

func (s *IPCServer) serveConn(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	enc := json.NewEncoder(conn)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req protocol.Envelope
		if err := json.Unmarshal(line, &req); err != nil {
			errEnv, _ := protocol.NewEnvelope(protocol.MsgError, "", "", "daemon", nil, protocol.ErrorPayload{
				Code:    "invalid_json",
				Message: err.Error(),
			})
			_ = enc.Encode(errEnv)
			// Do not read on: this may be a web page's HTTP request to the loopback port,
			// with a valid message hidden in its body.
			return
		}
		resp := s.handler(ctx, req)
		if err := enc.Encode(resp); err != nil {
			return
		}
	}
}

// IPCClient connects to the Local Edge Daemon over its local IPC endpoint.
type IPCClient struct {
	socketPath string
	timeout    time.Duration
}

// NewIPCClient creates a new IPCClient targeting socketPath.
func NewIPCClient(socketPath string) *IPCClient {
	return &IPCClient{
		socketPath: socketPath,
		timeout:    10 * time.Second,
	}
}

// Call sends a single Envelope to the daemon and returns its response Envelope.
func (c *IPCClient) Call(ctx context.Context, req protocol.Envelope) (protocol.Envelope, error) {
	network, target := parseIPCAddress(c.socketPath)
	var d net.Dialer
	d.Timeout = c.timeout
	conn, err := d.DialContext(ctx, network, target)
	if err != nil {
		return protocol.Envelope{}, fmt.Errorf("connect to local daemon (%s): %w (hint: start it with `agentsync daemon`)", c.socketPath, err)
	}
	defer conn.Close()

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(c.timeout))
	}

	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return protocol.Envelope{}, fmt.Errorf("send IPC request: %w", err)
	}

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return protocol.Envelope{}, fmt.Errorf("read IPC response: %w", err)
		}
		return protocol.Envelope{}, fmt.Errorf("daemon closed IPC connection without response")
	}

	var resp protocol.Envelope
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return protocol.Envelope{}, fmt.Errorf("decode IPC response: %w", err)
	}
	return resp, nil
}
