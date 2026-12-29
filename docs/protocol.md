# AgentSync Wire & MCP Protocol Specification

## Envelope Format

All messages exchanged between **MCP <-> Local Daemon** (newline-delimited JSON over Unix Domain Socket) and **Local Daemon <-> Central Server** (JSON frames over WebSocket `/ws`) use a common `Envelope`:

```json
{
  "type": "acquire_lock",
  "request_id": "a1b2c3d4e5f6",
  "workspace_id": "acme-backend",
  "node_id": "alice-9f2a1c0b",
  "clock": { "alice-9f2a1c0b": 4, "server": 7 },
  "timestamp": "2026-12-29T02:00:00Z",
  "payload": {
    "file_path": "internal/auth/token.go",
    "symbol_name": "VerifyToken",
    "intent": "enforce JWT expiry validation",
    "ttl_seconds": 120
  }
}
```

## Message Types

| Message Type | Direction | Description |
|---|---|---|
| `register` / `register_ack` | Daemon -> Server | Registers a node in a workspace and receives active locks/peers snapshot. |
| `heartbeat` / `heartbeat_ack` | Daemon -> Server | Keeps session alive and extends active lock TTLs. |
| `acquire_lock` / `acquire_lock_resp` | MCP -> Daemon -> Server | Requests a file or AST symbol lock. Returns `granted` or `blocking_lock` + `remaining_seconds`. |
| `release_lock` / `release_lock_resp` | MCP -> Daemon -> Server | Releases lock and publishes summary + unified diff + content snapshot. |
| `lock_event` | Server -> Daemons | Broadcasts `acquired`, `released`, or `expired` lock state changes. |
| `patch_broadcast` | Daemon <-> Server | Propagates file/symbol changes and unified diffs across peers. |
| `pulse_req` / `pulse_resp` | MCP -> Daemon -> Server | Fetches active agents, active locks, recent changes, and shadow conflicts. |
| `peer_context_req` / `peer_context_resp` | MCP -> Daemon -> Server | Fetches recent patches, locks, AST symbols, and shadow conflicts for one file. |
| `status_req` / `status_resp` | CLI -> Daemon | Returns local daemon runtime status for `agentsync status`. |

## Lock Conflict Rules

Given two lock requests `(fileA, symA)` and `(fileB, symB)`:
1. If normalized `fileA != fileB` -> **No conflict**.
2. If `symA` or `symB` is empty or `"*"` -> **Conflict** (whole-file lock overlaps every symbol).
3. Otherwise -> **Conflict** iff `symA == symB`.

## HTTP Endpoints (Central Server)

- `GET /ws` — WebSocket endpoint for Local Edge Daemons.
- `GET /healthz` — JSON liveness probe (`{"status":"ok"}`).
- `GET /api/v1/workspaces/{workspace_id}/pulse` — Read-only JSON workspace pulse snapshot.
