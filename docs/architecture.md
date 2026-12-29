# AgentSync Architecture

AgentSync decouples multi-agent code coordination from any specific IDE by splitting responsibilities into three clean layers packaged inside a single Go binary.

## 1. MCP Server Layer (`internal/mcp`)

- Speaks **Model Context Protocol (JSON-RPC 2.0)** over `stdin`/`stdout`.
- Launched automatically by each AI coding agent (Claude Code, Cursor, Windsurf, Cline, etc.) via `.mcp.json` or `.cursor/mcp.json`.
- Stateless adapter: translates MCP tool calls (`workspace_pulse`, `acquire_symbol_lock`, `release_symbol_lock`, `pull_peer_context`) into local IPC calls to the Local Edge Daemon.

## 2. Local Edge Daemon (`internal/daemon`)

Runs in the background per workspace on each developer's machine.

### Components
- **Local IPC Server (`ipc.go`):** Listens on a deterministic Unix Domain Socket (`$TMPDIR/agentsync-<workspace-hash>.sock`) for low-latency MCP and CLI requests.
- **Filesystem Watcher (`daemon.go`):** Uses `fsnotify` with 150ms debouncing to detect local edits across the workspace while ignoring `.git`, `node_modules`, `.agentsync`, and temporary editor swap files.
- **Tree-sitter AST Engine (`internal/ast` + `pkg/languages`):** Parses before/after snapshots to identify the exact symbols (`function`, `method`, `class`, `struct`, `interface`) modified by an edit.
- **Loop Guard (`loopguard.go`):** Before writing any remote patch to disk, registers `(file_path, sha256(content), origin="remote")` in an in-memory TTL cache (10s). When `fsnotify` triggers for that write, Loop Guard suppresses re-broadcasting it to the network, completely preventing infinite sync ping-pong loops.
- **Shadow Patcher (`shadow.go`):** Maintains a last-synced baseline hash per file. If an incoming remote patch targets a file whose disk hash has diverged from the baseline (uncommitted local edits), Shadow Patcher does **not** overwrite disk. Instead, it writes the remote content to `.agentsync/shadows/<file>.shadow` and attaches a `ShadowConflict` alert to `workspace_pulse` and `pull_peer_context`.

## 3. Central Coordination Server (`internal/server`)

Lightweight, self-hosted coordination hub (run natively or via Docker).

- **Distributed Symbol Lock Table (`lockmanager.go`):** Enforces mutual exclusion on `(workspace_id, file_path, symbol_name)`. A whole-file lock (`*`) conflicts with any symbol lock in that file, while distinct symbols (`VerifyToken` vs `RefreshToken`) in the same file can be locked concurrently by different agents.
- **TTL & Heartbeat Sweeper:** Every lock carries a TTL (default 120s, max 600s) refreshed by daemon heartbeats (every 15s). Disconnected daemons have all their locks released immediately; stale locks are swept automatically.
- **Vector Clocks (`internal/protocol/vclock.go`):** Every state transition (register, lock, release, patch) merges and ticks per-node logical clocks so peers can detect causal order (`before`, `after`, `concurrent`).
