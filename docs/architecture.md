# Architecture

One Go binary with three long-running roles:

```text
AI agent ─stdio (MCP)─ agentsync mcp ─unix socket─ agentsync daemon ─WebSocket─ agentsync server
                                                        │
                                                   project files
```

| Package | Contents |
|---|---|
| `cmd/agentsync` | Command line |
| `internal/mcp` | MCP server. Stateless: turns tool calls into requests to the daemon, starts it if needed |
| `internal/daemon` | Everything that touches your files |
| `internal/server` | Rooms, locks, order and relay of changes, dashboard, metrics |
| `internal/protocol` | Messages, encryption, invite codes, path checks |
| `internal/hook` | Reads what an agent reports about itself and keeps only what may be shared |
| `internal/teammap` | The page of `agentsync map` |
| `internal/merge` | Three-way line merge |
| `internal/ast`, `pkg/languages` | Tree-sitter symbols, symbol merge |
| `pkg/agents` | One adapter per AI agent |
| `tools/loadtest` | Load generator that checks delivery and order |

## The daemon

The central idea is the **baseline**: for each file, the last version known to be shared with the room.

- *Sending*: if a file differs from its baseline, the difference is a local edit. The daemon sends old and new version and makes the new one the baseline.
- *Receiving*: if the file equals its baseline, it is replaced. If it does not, there are unsent local edits, and the daemon merges with the version the change is based on.
- *No echo*: a received version becomes the baseline before the file watcher reports the write, so there is nothing to send.

| File | Role |
|---|---|
| `sync.go` | File watching and the worker that turns edits into changes; replay |
| `conn.go` | Connection, registration, outbox, locks after a reconnect |
| `shadow.go` | Baselines, applying and merging changes, conflicts, backups |
| `state.go` | What is remembered between runs |
| `eol.go` | Line endings |
| `gitstate.go` | Branch, HEAD, `.gitignore` |
| `filter.go` | Files that are never synced |
| `activity.go` | What agents do: collecting, sharing, and the view for the team map |
| `handlers.go`, `ipc.go` | Requests from the CLI and the MCP server |

**Line endings.** Baselines, hashes, merges and messages use LF for all text (`eol.go`). Only reading from and writing to the workspace converts, and a file keeps the line endings most of its lines have.

**Restarts.** `state.go` keeps the baselines on disk (as a reference to a git commit where possible, else as a private copy), together with the position in the room's history and open conflicts. They are written at most every two seconds, and only when the server has acknowledged everything, so a crash can lead to a change being sent twice but not to one being forgotten. After a start, files that differ from their saved baseline are edits, unless git changed them.

**One worker** does all sending. File events only mark a path as dirty; the worker waits until things have been quiet for 150 ms and compares with the baseline. A lost event is therefore harmless: a scan of sizes and times every 30 seconds finds what was missed.

**Git.** Before each pass the worker looks at `HEAD`. If git itself rewrote files (checkout, pull, rebase, reset), files that match the new commit become the baseline without being sent. If the branch changed, the daemon first leaves the old room.

**Delivery.** Changes stay in the outbox until the server acknowledges them. After a reconnect the daemon says which change it saw last, applies the missed ones, sends its outbox again (the server recognises duplicates by ID), and compares all files.

**Convergence.** A merge gives the same result whichever side is "local", so two machines that merge the same two changes end up with the same file.

**Activity.** Claude Code runs `agentsync hook claude` after every step, which hands one line to the daemon and exits. The daemon keeps the last eight actions of up to eight sessions and, at most once a second, sends an encrypted snapshot that replaces the previous one. Only a daemon whose map is open asks for the others' snapshots, so nobody pays for a view that nobody looks at. Snapshots contain ages instead of times, because clocks differ.

## The server

Each room has a lock. Under it a message changes the room's state, gets the next sequence number and is placed in the queue of every member; that is why all members see the same order. A separate goroutine per client writes its queue, so a slow client delays nobody. If its queue grows beyond 4096 messages or 48 MiB it is disconnected and catches up from the history when it returns.

The history keeps up to 1000 changes or 16 MiB per room, within a budget for all rooms. An *epoch* identifies the server process, because sequence numbers start again after a restart.

A lock lasts two minutes by default and is extended by heartbeats, ten minutes in total at most. After a lost connection it is kept for 30 seconds; after a clean exit it is released at once.
