# Protocol

Sync protocol version 2 (AgentSync 1.5). The types are defined in [`internal/protocol/messages.go`](../internal/protocol/messages.go).

## Envelope

All messages are JSON with the same envelope: one per line on the local socket, one per text frame on the WebSocket at `/ws`.

```json
{
  "type": "acquire_lock",
  "request_id": "a1b2c3d4e5f6",
  "workspace_id": "room-0123456789abcdef@main",
  "node_id": "alice-9f2a1c0b",
  "clock": { "alice-9f2a1c0b": 4 },
  "timestamp": "2026-12-31T10:00:00Z",
  "payload": { "file_path": "auth/token.go", "symbol_name": "VerifyToken", "intent": "check expiry" }
}
```

A reply repeats the `request_id`. A failed request is answered with `error` (`code`, `message`). The server takes the identity of the sender from the connection, not from the message.

## Connecting

```text
client                                        server
  register {node, room, epoch, last_seq, protocol: 2} ->
                                  <- register_ack {epoch, history_gap, locks, peers}
                                  <- patch_broadcast ...   (missed changes, oldest first)
                                  <- sync_ready {seq}
  patch_broadcast ...  ->
                                  <- patch_ack {id, seq}
```

- The first message must be `register`, within 10 seconds and at most 64 KiB. Later messages may have up to 4 MiB.
- The token goes into the header `Authorization: Bearer ...` or into `register`.
- `seq` numbers the changes of a room without gaps. It is only meaningful together with `epoch`.
- `history_gap: true` means some missed changes are no longer available.
- `protocol` tells the server what a node understands. Older nodes get no history, and `pulse_resp` names them in `outdated_peers` so that the others can be warned.
- A second registration with the same node ID replaces the first connection.

## Messages between daemon and server

| Type | Direction | Meaning |
|---|---|---|
| `register`, `register_ack`, `sync_ready` | both | See above |
| `heartbeat`, `heartbeat_ack` | both | Every 15 s; extends locks |
| `patch_broadcast` | both | A change |
| `patch_ack` | to client | The change is stored. Sending the same ID again is harmless |
| `acquire_lock`, `acquire_lock_resp` | both | |
| `release_lock`, `release_lock_resp` | both | With `patch_id` the change was already sent as `patch_broadcast` |
| `force_unlock`, `force_unlock_resp` | both | Releases the sender's own locks |
| `lock_event` | to client | `acquired`, `released` or `expired` |
| `pulse_req`, `pulse_resp` | both | Snapshot of the room |
| `peer_context_req`, `peer_context_resp` | both | Recent changes of one file |
| `activity` | to server | What the agents on this machine do, encrypted, at most 4 KiB. Replaces the previous one; empty means "not shared". Not acknowledged and not forwarded |
| `activity_req`, `activity_resp` | both | Activity that changed after revision `since`, oldest first, at most 100 machines; ask again from `revision` for more. If `forgotten` is beyond the reader's position, it missed somebody leaving and starts again from 0 |
| `error` | to client | |

The `activity` messages exist since 1.6. A server that knows them says `"activity": true` in `register_ack`; clients do not send them to others.

Only between CLI or MCP server and daemon: `status_req`, `resolve_conflict`, `shutdown`, `activity_report` (from an agent's hook), `activity_share`, `team_req` and their replies.

## A change

| Field | Meaning |
|---|---|
| `id`, `seq` | Chosen by the sender; assigned by the server |
| `file_path` | Relative, with `/` |
| `base_hash`, `content_hash` | SHA-256 before and after; empty if the file did not or does not exist |
| `symbol_name`, `summary`, `developer`, `agent` | Shown to people and agents |
| `encrypted_payload` | `v2:` + base64(nonce + AES-256-GCM(gzip(JSON))) |

The encrypted JSON contains the new content (`content` or `binary`), the previous version (`base`), a unified diff, the changed symbols, `executable`, `crlf` and `deleted`. Text has LF line endings here and in the hashes; `crlf` says that the sender's file has CRLF, which matters to those who do not have the file yet. Room, ID, path, sender and both hashes are authenticated as additional data.

## Lock rules

Two locks of different owners conflict if they are on the same file and either covers the whole file (`*`) or both name the same symbol.

## HTTP

| Path | Token | |
|---|---|---|
| `GET /healthz` | no | Liveness and totals, JSON |
| `GET /metrics` | no | Totals, Prometheus format |
| `GET /` | no | Dashboard page; its data needs the token |
| `GET /api/v1/overview?workspace=ID` | yes | Without `workspace`, all rooms, only on servers with a token |
| `GET /api/v1/workspaces/ID/pulse` | yes | Snapshot of a room, never with code |
