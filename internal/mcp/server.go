package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Omeraydognn/AgentSync/internal/daemon"
	"github.com/Omeraydognn/AgentSync/internal/protocol"
)

const (
	ProtocolVersion = "2025-06-18"
	ServerName      = "agentsync"
)

// RPCClient abstracts communication with the Local Edge Daemon for easy testing.
type RPCClient interface {
	Call(ctx context.Context, req protocol.Envelope) (protocol.Envelope, error)
}

// Server implements a Model Context Protocol (MCP) JSON-RPC 2.0 server over stdio.
type Server struct {
	client        RPCClient
	workspaceRoot string
	workspaceID   string
	developer     string
	agent         string
	autoStart     bool
	version       string
	startMu       sync.Mutex
}

// Config configures the MCP stdio server.
type Config struct {
	SocketPath    string
	Client        RPCClient
	WorkspaceRoot string
	WorkspaceID   string
	Developer     string
	Agent         string
	Version       string
	AutoStart     bool // Automatically spawn `agentsync daemon` in background if not running
}

// NewServer creates a new MCP stdio server backed by the Local Edge Daemon.
func NewServer(cfg Config) *Server {
	client := cfg.Client
	if client == nil {
		client = daemon.NewIPCClient(cfg.SocketPath)
	}
	return &Server{
		client:        client,
		workspaceRoot: cfg.WorkspaceRoot,
		workspaceID:   cfg.WorkspaceID,
		developer:     cfg.Developer,
		agent:         cfg.Agent,
		autoStart:     cfg.AutoStart,
		version:       cfg.Version,
	}
}

// callDaemon invokes the local daemon, automatically spawning it in the background
// if AutoStart is enabled and the daemon is not yet running (zero-touch UX).
func (s *Server) callDaemon(ctx context.Context, req protocol.Envelope) (protocol.Envelope, error) {
	resp, err := s.client.Call(ctx, req)
	if err == nil || !s.autoStart || s.workspaceRoot == "" {
		return resp, err
	}

	s.startMu.Lock()
	// Re-check in case another goroutine already started the daemon.
	if resp2, err2 := s.client.Call(ctx, req); err2 == nil {
		s.startMu.Unlock()
		return resp2, nil
	}
	spawnErr := s.spawnBackgroundDaemon()
	s.startMu.Unlock()
	if spawnErr != nil {
		return protocol.Envelope{}, fmt.Errorf("start agentsync daemon: %w", spawnErr)
	}

	// Wait up to 10 seconds (large repositories take a moment to scan) for the newly spawned daemon socket to accept connections.
	deadline := time.Now().Add(10 * time.Second)
	var lastErr error
	for time.Now().Before(deadline) {
		time.Sleep(150 * time.Millisecond)
		resp, lastErr = s.client.Call(ctx, req)
		if lastErr == nil {
			return resp, nil
		}
	}
	return protocol.Envelope{}, lastErr
}

func (s *Server) spawnBackgroundDaemon() error {
	var args []string
	if s.developer != "" {
		args = append(args, "--developer", s.developer)
	}
	if s.agent != "" {
		args = append(args, "--agent", s.agent)
	}
	return daemon.SpawnBackground(s.workspaceRoot, args...)
}

// negotiateVersion answers with the client's protocol version if we support it, which only
// takes the parts of MCP that all of these versions share.
func negotiateVersion(params json.RawMessage) string {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	switch p.ProtocolVersion {
	case "2024-11-05", "2025-03-26":
		return p.ProtocolVersion
	}
	return ProtocolVersion
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"` // null if the request could not be parsed
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDefinition struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type toolCallParams struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type toolContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolCallResult struct {
	Content []toolContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

// ServeStdio reads newline-delimited JSON-RPC 2.0 messages from r and writes responses to w.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}

		var req jsonRPCRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(jsonRPCResponse{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32700, Message: "parse error: " + err.Error()},
			})
			continue
		}

		resp := s.handleRequest(ctx, req)
		if resp != nil {
			if err := enc.Encode(resp); err != nil {
				return err
			}
		}
	}
	return scanner.Err()
}

func (s *Server) handleRequest(ctx context.Context, req jsonRPCRequest) *jsonRPCResponse {
	// Notifications have no id and require no response.
	isNotification := len(req.ID) == 0 || string(req.ID) == "null"

	switch req.Method {
	case "initialize":
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": negotiateVersion(req.Params),
				"capabilities": map[string]any{
					"tools": map[string]any{
						"listChanged": false,
					},
				},
				"serverInfo": map[string]any{
					"name":    ServerName,
					"version": s.version,
				},
			},
		}

	case "notifications/initialized", "initialized":
		if isNotification {
			return nil
		}
		return &jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "ping":
		if isNotification {
			return nil
		}
		return &jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": toolDefinitions(),
			},
		}

	case "tools/call":
		var params toolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return &jsonRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &jsonRPCError{Code: -32602, Message: "invalid tools/call params: " + err.Error()},
			}
		}
		res := s.callTool(ctx, params)
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}

	default:
		if isNotification {
			return nil
		}
		return &jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func toolDefinitions() []toolDefinition {
	return []toolDefinition{
		{
			Name:        "workspace_pulse",
			Description: "Returns active developers, AI agents, symbol/file locks, recent peer changes, and any shadow buffer conflicts across the distributed workspace.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
		{
			Name:        "acquire_symbol_lock",
			Description: "Acquires a distributed lock on a file or Tree-sitter AST symbol (function, method, class, struct) before editing. If locked by another agent, returns the blocking agent, their intent, and estimated remaining time.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_path": map[string]any{
						"type":        "string",
						"description": "Relative path to the file in the workspace (e.g., internal/auth/token.go).",
					},
					"symbol_name": map[string]any{
						"type":        "string",
						"description": "Optional AST symbol name (e.g., VerifyToken or AuthService.Login). Omit or pass '*' to lock the entire file.",
					},
					"intent": map[string]any{
						"type":        "string",
						"description": "Short explanation of why you are editing this symbol/file.",
					},
					"ttl_seconds": map[string]any{
						"type":        "integer",
						"description": "Optional lock TTL in seconds (default 120, max 600).",
					},
				},
				"required": []string{"file_path", "intent"},
			},
		},
		{
			Name:        "release_symbol_lock",
			Description: "Releases a previously acquired symbol or file lock, publishes an intent summary and unified diff patch to remote peers.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_path": map[string]any{
						"type":        "string",
						"description": "Relative path to the file.",
					},
					"symbol_name": map[string]any{
						"type":        "string",
						"description": "Symbol name locked previously (or '*' for whole file).",
					},
					"summary": map[string]any{
						"type":        "string",
						"description": "Concise summary of the changes made for peer agents.",
					},
				},
				"required": []string{"file_path", "summary"},
			},
		},
		{
			Name:        "pull_peer_context",
			Description: "Fetches recent remote agent changes, diffs, active locks, Tree-sitter AST symbols (including which symbols are free), and any shadow conflicts for a specific file.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_path": map[string]any{
						"type":        "string",
						"description": "Relative path to the file.",
					},
					"limit": map[string]any{
						"type":        "integer",
						"description": "Maximum number of recent patches to return (default 10).",
					},
				},
				"required": []string{"file_path"},
			},
		},
		{
			Name:        "resolve_shadow_conflict",
			Description: "Resolves an active shadow buffer conflict on a file after inspecting the remote shadow diff via pull_peer_context. Strategies: 'keep_local', 'accept_remote', or 'mark_merged'.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"file_path": map[string]any{
						"type":        "string",
						"description": "Relative path to the file with the shadow conflict.",
					},
					"strategy": map[string]any{
						"type":        "string",
						"enum":        []string{"keep_local", "accept_remote", "mark_merged"},
						"description": "Resolution strategy: keep_local (discard shadow), accept_remote (overwrite disk with shadow), or mark_merged (after manually combining both).",
					},
				},
				"required": []string{"file_path", "strategy"},
			},
		},
	}
}

func (s *Server) callTool(ctx context.Context, params toolCallParams) toolCallResult {
	switch params.Name {
	case "workspace_pulse":
		return s.handleWorkspacePulse(ctx)
	case "acquire_symbol_lock":
		return s.handleAcquireLock(ctx, params.Arguments)
	case "release_symbol_lock":
		return s.handleReleaseLock(ctx, params.Arguments)
	case "pull_peer_context":
		return s.handlePullPeerContext(ctx, params.Arguments)
	case "resolve_shadow_conflict":
		return s.handleResolveShadowConflict(ctx, params.Arguments)
	default:
		return errorResult("unknown tool: " + params.Name)
	}
}

func (s *Server) handleWorkspacePulse(ctx context.Context) toolCallResult {
	req, _ := protocol.NewEnvelope(protocol.MsgPulseReq, "mcp-pulse", s.workspaceID, "mcp", nil, nil)
	resp, err := s.callDaemon(ctx, req)
	if err != nil {
		return errorResult(err.Error())
	}
	if resp.Type == protocol.MsgError {
		var ep protocol.ErrorPayload
		_ = resp.DecodePayload(&ep)
		return errorResult(ep.Message)
	}
	var pulse protocol.PulseResponse
	if err := resp.DecodePayload(&pulse); err != nil {
		return errorResult("decode pulse: " + err.Error())
	}
	return jsonResult(pulse, false)
}

func (s *Server) handleAcquireLock(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args protocol.AcquireLockRequest
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errorResult("invalid arguments: " + err.Error())
	}
	if strings.TrimSpace(args.FilePath) == "" {
		return errorResult("file_path is required")
	}
	if args.Developer == "" {
		args.Developer = s.developer
	}
	if args.Agent == "" {
		args.Agent = s.agent
	}

	req, _ := protocol.NewEnvelope(protocol.MsgAcquireLock, "mcp-acq", s.workspaceID, "mcp", nil, args)
	resp, err := s.callDaemon(ctx, req)
	if err != nil {
		return errorResult(err.Error())
	}
	if resp.Type == protocol.MsgError {
		var ep protocol.ErrorPayload
		_ = resp.DecodePayload(&ep)
		return errorResult(ep.Message)
	}
	var lockResp protocol.AcquireLockResponse
	if err := resp.DecodePayload(&lockResp); err != nil {
		return errorResult("decode acquire_symbol_lock response: " + err.Error())
	}
	if lockResp.BlockingLock != nil && lockResp.RemainingSeconds == 0 {
		lockResp.RemainingSeconds = lockResp.BlockingLock.RemainingSeconds(time.Now().UTC())
	}
	return jsonResult(lockResp, false)
}

func (s *Server) handleReleaseLock(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args protocol.ReleaseLockRequest
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errorResult("invalid arguments: " + err.Error())
	}
	if strings.TrimSpace(args.FilePath) == "" {
		return errorResult("file_path is required")
	}

	req, _ := protocol.NewEnvelope(protocol.MsgReleaseLock, "mcp-rel", s.workspaceID, "mcp", nil, args)
	resp, err := s.callDaemon(ctx, req)
	if err != nil {
		return errorResult(err.Error())
	}
	if resp.Type == protocol.MsgError {
		var ep protocol.ErrorPayload
		_ = resp.DecodePayload(&ep)
		return errorResult(ep.Message)
	}
	var relResp protocol.ReleaseLockResponse
	if err := resp.DecodePayload(&relResp); err != nil {
		return errorResult("decode release_symbol_lock response: " + err.Error())
	}
	return jsonResult(relResp, !relResp.Released)
}

func (s *Server) handlePullPeerContext(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args protocol.PeerContextRequest
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errorResult("invalid arguments: " + err.Error())
	}
	if strings.TrimSpace(args.FilePath) == "" {
		return errorResult("file_path is required")
	}

	req, _ := protocol.NewEnvelope(protocol.MsgPeerContextReq, "mcp-ctx", s.workspaceID, "mcp", nil, args)
	resp, err := s.callDaemon(ctx, req)
	if err != nil {
		return errorResult(err.Error())
	}
	if resp.Type == protocol.MsgError {
		var ep protocol.ErrorPayload
		_ = resp.DecodePayload(&ep)
		return errorResult(ep.Message)
	}
	var ctxResp protocol.PeerContextResponse
	if err := resp.DecodePayload(&ctxResp); err != nil {
		return errorResult("decode pull_peer_context response: " + err.Error())
	}
	return jsonResult(ctxResp, false)
}

func (s *Server) handleResolveShadowConflict(ctx context.Context, rawArgs json.RawMessage) toolCallResult {
	var args protocol.ResolveConflictRequest
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return errorResult("invalid arguments: " + err.Error())
	}
	if strings.TrimSpace(args.FilePath) == "" || strings.TrimSpace(args.Strategy) == "" {
		return errorResult("file_path and strategy are required")
	}

	req, _ := protocol.NewEnvelope(protocol.MsgResolveConflict, "mcp-resolve", s.workspaceID, "mcp", nil, args)
	resp, err := s.callDaemon(ctx, req)
	if err != nil {
		return errorResult(err.Error())
	}
	if resp.Type == protocol.MsgError {
		var ep protocol.ErrorPayload
		_ = resp.DecodePayload(&ep)
		return errorResult(ep.Message)
	}
	var res protocol.ResolveConflictResponse
	if err := resp.DecodePayload(&res); err != nil {
		return errorResult("decode resolve_shadow_conflict response: " + err.Error())
	}
	return jsonResult(res, !res.Resolved)
}

func jsonResult(v any, isErr bool) toolCallResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return errorResult(fmt.Sprintf("marshal result: %v", err))
	}
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: string(b)}},
		IsError: isErr,
	}
}

func errorResult(msg string) toolCallResult {
	return toolCallResult{
		Content: []toolContent{{Type: "text", Text: msg}},
		IsError: true,
	}
}
