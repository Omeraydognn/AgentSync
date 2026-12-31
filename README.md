# AgentSync

[![CI](https://github.com/Omeraydognn/AgentSync/actions/workflows/ci.yml/badge.svg)](https://github.com/Omeraydognn/AgentSync/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/Omeraydognn/AgentSync)](https://github.com/Omeraydognn/AgentSync/releases/latest)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Real-time teamwork for people and AI coding agents who work on the same repository.**

*[Türkçe README](README.tr.md)*

When you save a file, your teammates have the change on their disk a moment later: no commit, no push, no pull. Before an AI agent edits a function it can lock it, so two agents do not rewrite the same code at once. Everything is encrypted on your machine; the server in the middle cannot read your code.

It works with Claude Code, Cursor, GitHub Copilot, Windsurf, Codex, Gemini CLI, Antigravity, Cline and Roo Code, and equally well for people who just use an editor.

**Contents:** [What it does](#what-it-does) · [Quick start](#quick-start) · [Daily use](#daily-use) · [Team map](#see-what-everybodys-agent-is-doing) · [Conflicts](#what-happens-when-two-people-edit-the-same-thing) · [What is synced](#what-is-synced-and-what-is-not) · [Agents](#supported-ai-agents) · [Security](#security-and-privacy) · [Own server](#run-your-own-server) · [Scale](#how-many-people-can-it-handle) · [Troubleshooting](#troubleshooting)

## What it does

| Without AgentSync | With AgentSync |
|---|---|
| You see a teammate's work after they commit and push. | You see it when they save. |
| Two agents rewrite the same function; one result is thrown away at merge time. | The second agent is told who is editing the function, why, and what else is free. |
| Merge conflicts appear days later. | They appear within seconds, while both people still remember what they did. |

AgentSync **does not replace git**. It shares work in progress; you still commit, push and review as usual.

```text
 your computer                                              a teammate's computer
┌──────────────────────────────┐                          ┌──────────────────────────────┐
│ AI agent ── agentsync mcp    │                          │    agentsync mcp ── AI agent │
│                 │            │     ┌──────────────┐     │            │                 │
│ files ── agentsync daemon ───┼────►│  agentsync   │◄────┼─── agentsync daemon ── files │
│          (encrypts, merges)  │     │   server     │     │  (decrypts, merges)          │
└──────────────────────────────┘     │ (ciphertext) │     └──────────────────────────────┘
                                     └──────────────┘
```

One program does all of it: the background *daemon*, the *MCP server* your agent talks to, the *coordination server* and the command line.

## Quick start

You need: a git repository that everybody on the team has cloned.

### 1. One person creates the room

Run this **inside your project folder**.

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.sh | bash
```

Windows (PowerShell):

```powershell
irm https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.ps1 | iex
```

This installs `agentsync` for your user (no administrator rights), sets up the AI agents it finds, starts the background daemon and prints an **invite code** such as `ASYNC-7K4M-9P2X-Q8R3-T5V2`.

> Whoever has the invite code can read and change the synced files. Send it privately, like a password.

### 2. Everybody else joins

Run this inside **your clone of the same project**, on the same branch.

macOS and Linux:

```bash
curl -fsSL https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.sh | bash -s -- ASYNC-7K4M-9P2X-Q8R3-T5V2
```

Windows (PowerShell):

```powershell
$env:AGENTSYNC_CODE = "ASYNC-7K4M-9P2X-Q8R3-T5V2"; irm https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.ps1 | iex
```

If `agentsync` is already installed, this is enough on every system:

```bash
agentsync join ASYNC-7K4M-9P2X-Q8R3-T5V2
```

### 3. Check that it works

```bash
agentsync status
```

`[CONNECTED]` and `Peers: 2` (or more) mean you are in the same room. Change a file, save it, and look at it on the other computer.

Restart your AI agent or reload its window once, so that it picks up the new tools.

### Other ways to install

- Download a binary from the [releases page](https://github.com/Omeraydognn/AgentSync/releases/latest) and verify it with `checksums.txt`.
- Build it with Go 1.24+ and a C compiler: `go install github.com/Omeraydognn/AgentSync/cmd/agentsync@latest`

## Daily use

There is nothing to do. The daemon runs in the background and your agent starts it if it is not running.

| Command | What it does |
|---|---|
| `agentsync status` | Connection, teammates, locks, conflicts, unsent changes |
| `agentsync code` | Shows the invite code again |
| `agentsync doctor` | Checks the whole setup and tells you what is wrong |
| `agentsync map` | Opens the [team map](#see-what-everybodys-agent-is-doing) in your browser |
| `agentsync activity on` | Lets your teammates see what your agent does; `off` stops it |
| `agentsync logs` | What the daemon did recently |
| `agentsync stop` | Stops syncing this project |
| `agentsync init` | Starts it again; also sets up newly installed agents |
| `agentsync unlock` | Releases locks a crashed agent left behind |
| `agentsync create` | Creates a **new** room, for example after somebody left the team |

After a computer restart, syncing resumes when your agent starts, or when you run `agentsync init`.

**Branches.** Every git branch is a room of its own. When you switch branches, AgentSync switches rooms by itself, and nothing leaks from one branch into another. Files changed by `git pull`, `merge`, `rebase` or `checkout` are not sent to teammates: they get them through git.

**Offline.** Keep working, and restart your computer if you like. Your changes are sent when you are back, and you receive what you missed.

### What the AI agent gets

`agentsync init` registers an [MCP](https://modelcontextprotocol.io) server with these tools and adds a short instruction to the agent's rules file:

| Tool | Purpose |
|---|---|
| `workspace_pulse` | Who is here, what is locked, what changed recently |
| `acquire_symbol_lock` | Lock a function, class or file before editing it. If it is taken, the answer says by whom, why, and which symbols are free |
| `release_symbol_lock` | Send the finished edit with a one-line summary and unlock |
| `pull_peer_context` | Recent changes to one file, as diffs |
| `resolve_shadow_conflict` | Settle a conflict |

While an agent holds a lock on a file, its half-finished edits stay on its machine; teammates get the result when the lock is released. A lock ends by itself after ten minutes at most.

Locks are an agreement between agents that follow the instruction. They do not stop anybody from editing a file by hand; the merge described next takes care of that.

## See what everybody's agent is doing

```bash
agentsync map
```

![Team map: two teammates, the files their agents work on, and a list of what happened](docs/images/team-map.jpg)

<sub>From a test with two copies of a small project and two real Claude Code sessions, in a Turkish browser.</sub>

This opens a live page on your computer. Everybody in the room has a pot, every file somebody works on is a card between them, and a bot walks to a file when an agent reads or changes it. Files that several people are on get a yellow frame. Next to it you see locks with their reason, open conflicts, and what happened last. The page is in English or Turkish, depending on your browser.

Changes, locks and conflicts are shown for every agent. What an agent *reads and does in between* is only shown if its owner agrees. Each person decides that for themselves:

```bash
agentsync activity on
```

| Teammates see | They never see |
|---|---|
| Which files your agent reads and changes, and how many lines | Commands, search terms, web addresses, prompts, file contents |
| *That* it searches, runs a command, uses the web or starts a helper | Names of files that are ignored by git, outside the project, or on the list of files that are never synced |
| Whether it works, waits for you or has finished | Anything after `agentsync activity off` |

- This works with **Claude Code**. It reports through [hooks](https://code.claude.com/docs/en/hooks) that the command adds to `.claude/settings.local.json`; your other settings there stay as they are. Other agents have no such reports here yet, so you see only their changes and locks.
- It is encrypted like your code, never written to disk, and gone when you disconnect. It needs an invite code or a passphrase.
- The server has to run AgentSync 1.6 or later. With 1.5 the map still shows changes, locks and conflicts.
- A teammate who shares nothing is shown as exactly that, not as idle.

The look comes from [Clue](https://github.com/justbiar/clue) by justbiar (MIT), which draws such a map for the agents on one computer.

## What happens when two people edit the same thing

1. **Different places in a file**: both changes are kept. AgentSync does a three-way merge like git, and for the languages it can parse it also merges function by function. If the merged file no longer parses, it is treated as a conflict.
2. **The same lines**: nobody's file is touched. The other version is stored in `.agentsync/shadows/`, and `agentsync status` and the agent's `workspace_pulse` report the conflict. Ask your agent to resolve it with `resolve_shadow_conflict`:
   - `keep_local`: my version wins and is sent to the team
   - `accept_remote`: their version replaces mine; mine is kept in `.agentsync/trash/`
   - `mark_merged`: I have combined both by hand
3. **One edits, one deletes**: the edit wins. Every file deleted by a teammate is first copied to `.agentsync/trash/`.

Languages merged function by function: Go, Python, JavaScript, TypeScript, TSX, Java, C, C++, C#, Rust, Ruby, PHP. Every other text file is merged by line. Binary files are synced but cannot be merged.

## What is synced, and what is not

Synced: files in your project that git does not ignore.

Never synced, in either direction:

- everything in `.gitignore`
- secrets: `.env*` (except `.env.example` and the like), private keys, `.npmrc`, `.netrc`, `credentials.json` and similar
- settings that make tools run commands: `.vscode/`, `.idea/`, `.husky/`, `.claude/`, `.cursor/`, `.mcp.json` and similar. A teammate's computer must not be able to start programs on yours that way
- `node_modules`, `vendor`, `dist`, `build`, `target`, `.next`, `venv`, `__pycache__`
- files over 1 MiB, and symbolic links

Good to know:

- **Line endings** may differ between teammates, as they do between Windows and Mac or Linux. Every existing file keeps the ones it has on your computer, and changing only the line endings is not sent. New files arrive with the line endings of their author.
- Edits made **while the daemon is stopped** are sent when it starts again. The exception is work you committed or pulled in the meantime: teammates get that through git.
- `git stash` and `git checkout -- file` change files like an editor does, so they are synced.
- Somebody who joins later receives the changes the server still remembers. Pull before you join.

## Supported AI agents

`agentsync init` configures the agents it finds. Choose yourself with `--agents claude,cursor` or `--agents all`.

| Agent | Tools (MCP) | Instructions |
|---|---|---|
| Claude Code | `.mcp.json` | `CLAUDE.md` |
| Cursor | `.cursor/mcp.json` | `.cursor/rules/agentsync.mdc`, `.cursorrules` |
| GitHub Copilot (VS Code) | `.vscode/mcp.json` | `.github/copilot-instructions.md` |
| OpenAI Codex | `.codex/config.toml`, `~/.codex/config.toml` | `AGENTS.md` |
| Gemini CLI | `.gemini/settings.json` | `GEMINI.md` |
| Windsurf | `.windsurf/mcp.json`, `~/.codeium/windsurf/mcp_config.json` | `.windsurfrules` |
| Antigravity | `~/.gemini/antigravity/mcp_config.json` | `.agents/rules/agentsync.md`, `AGENTS.md` |
| Cline, Roo Code | `.cline/mcp.json`, `.roo/mcp.json` | `.clinerules`, `.roorules` |
| Aider, OpenCode | not set up automatically | `CONVENTIONS.md`, `AGENTS.md` |

`--local-only` leaves your home folder alone. The MCP files contain the path of the program on your computer, so do not commit them; each teammate gets their own from `agentsync join`. The instruction files can be committed.

## Security and privacy

- **End-to-end encryption.** File contents and diffs are encrypted with AES-256-GCM on your machine, with a key derived from the invite code (80 random bits). The code itself is never sent to the server. Changes that are not encrypted with your room's key are refused, so the server cannot plant code either.
- **What the server can see:** file paths, names of changed functions, edit summaries and lock intents, display names, computer names, branch names, times and sizes. Agent activity, if you share it, is encrypted; the server sees only that and when you share. If that is too much, [run your own server](#run-your-own-server).
- **The invite code is the only key.** Everybody who has it is a full member. To remove somebody, run `agentsync create` and share the new code. With `--key "a passphrase"` on `create` and `join`, a leaked invite code alone is not enough to read code.
- It is stored in `.agentsync/config.json`, readable only by you and ignored by git.
- Treat a room like push access: members can change your source files, and you will probably run them.

Details and how to report a vulnerability: [SECURITY.md](SECURITY.md).

## Run your own server

By default AgentSync uses a small public server so that you can try it at once. It runs on a free plan **without any guarantee of availability**. For real work, and certainly for larger teams, run your own; it is the same program.

```bash
export AGENTSYNC_TOKEN="$(openssl rand -hex 32)"
docker compose up -d
```

or without Docker:

```bash
AGENTSYNC_TOKEN="a long random string" agentsync server --listen :8765
```

Then create the room on it; `agentsync code` prints the matching command for your teammates:

```bash
agentsync create --server wss://sync.example.com --token "a long random string"
```

Put a reverse proxy with TLS in front of a server that is reachable from the internet. Examples for Caddy, nginx, Kubernetes, Fly.io and Render, along with sizing and monitoring: **[docs/self-hosting.md](docs/self-hosting.md)**.

## How many people can it handle?

Measured with [`tools/loadtest`](tools/loadtest/main.go), which opens real WebSocket connections and checks that every client receives every change exactly once and in order. Server and all clients ran on one laptop (Apple M4, 10 cores), 4 KB per change, 18 seconds per run:

| 1000 clients in... | Changes sent | Delivered | Latency p50 / p99 |
|---|---|---|---|
| one room, 20 changes/s | 359 | 358,641 of 358,641 | 7.9 ms / 15.6 ms |
| 100 rooms, 500 changes/s in total | 8,923 | 80,307 of 80,307 | 0.6 ms / 1.6 ms |
| one room, 20 changes/s, about 20 connections cut every second | 359 | 358,641 of 358,641 | 7.2 ms / 16.6 ms |

The server used at most 184 MB of memory.

This measures the server on a local machine, not your internet connection. Traffic grows with team size times activity: a 4 KB change in a room of 1000 people is 4 MB for the server to send. [docs/self-hosting.md](docs/self-hosting.md#sizing) shows how to calculate it. You can repeat the measurement with `make loadtest`.

Large teams normally work on many branches, which are separate rooms, so real rooms are much smaller.

## Troubleshooting

Start with `agentsync doctor` and `agentsync status`.

| Problem | What to do |
|---|---|
| `Peers: 1` although others are connected | Compare the invite code (`agentsync code`) and the branch (`git branch`). Both must be the same. |
| `DISCONNECTED` | `status` shows the reason under *Last error*. Work continues offline and is sent later. |
| `Code is NOT exchanged with ...` | These teammates still use a version before 1.5. They have to run the install command again. |
| `the server runs an older agentsync version` | Update the server first, then the clients. |
| `cannot read a change ...` | The teammate has another `--key`, or a version before 1.5. Everybody in a room needs 1.5 or later. |
| A file does not arrive | Is it in `.gitignore`, over 1 MiB, or on the [list above](#what-is-synced-and-what-is-not)? Does the sender hold a lock on it? |
| Linux: `cannot watch ...` | `sudo sysctl fs.inotify.max_user_watches=524288` |
| *Some changes ... are no longer available* | You were away longer than the server remembers. Commit or stash, then `git pull`. |
| The map says a teammate *does not share activity* | They have to run `agentsync activity on`. |
| Activity is on, but the map shows nothing | Restart Claude Code once. `agentsync activity status` shows the setting. |
| A file is gone | Look in `.agentsync/trash/`. |

**Update:** run the install command again. **Remove:** `agentsync stop`, delete `.agentsync/` in the project and the `agentsync` program.

## Contributing

Bug reports and pull requests are welcome. A new language or a new AI agent is a single file: see [CONTRIBUTING.md](CONTRIBUTING.md). How it works inside: [docs/architecture.md](docs/architecture.md) and [docs/protocol.md](docs/protocol.md). Changes per version: [CHANGELOG.md](CHANGELOG.md).

## License

[MIT](LICENSE). The team map contains drawings from Clue, see [THIRD_PARTY_LICENSES.md](THIRD_PARTY_LICENSES.md).
