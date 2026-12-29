package daemon

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

// DefaultSocketPath returns a deterministic local IPC endpoint for a workspace:
// - macOS / Linux: Unix Domain Socket in os.TempDir() (avoids 104-byte path limit)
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
	short := hex.EncodeToString(sum[:6])
	return filepath.Join(os.TempDir(), fmt.Sprintf("agentsync-%s.sock", short))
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
}

// NewIPCServer creates a new IPCServer at socketPath.
func NewIPCServer(socketPath string, handler IPCHandler) *IPCServer {
	return &IPCServer{
		socketPath: socketPath,
		handler:    handler,
	}
}

// Start binds the IPC listener and serves requests until ctx is cancelled.
func (s *IPCServer) Start(ctx context.Context) error {
	network, target := parseIPCAddress(s.socketPath)
	if network == "unix" {
		_ = os.Remove(target)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
	}
	ln, err := net.Listen(network, target)
	if err != nil {
		return fmt.Errorf("listen %s %s: %w", network, target, err)
	}
	s.listener = ln

	go func() {
		<-ctx.Done()
		_ = ln.Close()
		if network == "unix" {
			_ = os.Remove(target)
		}
	}()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-ctx.Done():
				return nil
			default:
				return err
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
			continue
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
