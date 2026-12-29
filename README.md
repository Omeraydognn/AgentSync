# AgentSync

**Production-Ready, IDE-Independent Distributed Real-Time Coordination for AI Coding Agents**

AgentSync lets teams of developers on different machines using different AI coding agents (**Claude Code, Cursor, GitHub Copilot, Windsurf, OpenAI Codex CLI, Gemini CLI / Antigravity, Cline, Roo Code, Aider, OpenCode / Zed**) work simultaneously on the **same repository — and even the same file** — without overwriting each other's code, triggering infinite sync loops, or breaking builds.

Shipped as a **single Go binary (`agentsync`)** with zero IDE lock-in, zero blockchain dependencies, and production-grade Docker & Kubernetes deployment manifests.

---

## Architecture

```text
  PC 1 (Claude Code)     PC 2 (Cursor)     PC 3 (Windsurf)     PC 4 (Copilot / Codex)
        │                     │                   │                     │
  agentsync mcp         agentsync mcp       agentsync mcp         agentsync mcp
        │ (IPC)               │ (IPC)             │ (IPC)               │ (IPC)
  agentsync daemon      agentsync daemon    agentsync daemon      agentsync daemon
   ├─ fsnotify           ├─ fsnotify         ├─ fsnotify           ├─ fsnotify
   ├─ Tree-sitter AST    ├─ Tree-sitter AST  ├─ Tree-sitter AST    ├─ Tree-sitter AST
   ├─ AST Symbol Merge   ├─ AST Symbol Merge ├─ AST Symbol Merge   ├─ AST Symbol Merge
   ├─ Loop Guard         ├─ Loop Guard       ├─ Loop Guard         ├─ Loop Guard
   └─ Shadow Patcher     └─ Shadow Patcher   └─ Shadow Patcher     └─ Shadow Patcher
        └─────────────────────┴─────────┬─────────┴─────────────────────┘
                                        │ WebSocket (Auth Token + Vector Clocks)
                                        ▼
                      ┌─────────────────────────────────────┐
                      │ agentsync server (Central Hub)      │
                      │  ├─ Token Auth & Path Validation    │
                      │  ├─ Symbol Lock Table (TTL/HB)      │
                      │  ├─ Vector Clocks & Idle GC         │
                      │  ├─ Live Web Dashboard (/)          │
                      │  └─ Prometheus Metrics (/metrics)   │
                      └─────────────────────────────────────┘
```

---

## Why Teams Can Code in Parallel Without Friction

- **True AST Symbol-Level Merging (`internal/ast/patcher.go`):** 4 developers can lock and edit 4 different functions (`FuncA`, `FuncB`, `FuncC`, `FuncD`) in the **exact same file** simultaneously. When patches arrive, Tree-sitter splices only the changed AST symbols into peers' files without touching uncommitted local edits.
- **11 Tree-sitter Languages Built-In:** Go, Python, TypeScript, TSX, JavaScript, Rust, Java, C, C++, C#, Ruby, PHP.
- **10 Universal AI Agent Adapters (`agentsync init`):** Claude Code, Cursor (`.cursor/mcp.json` + `.cursor/rules/agentsync.mdc`), GitHub Copilot / VS Code (`.vscode/mcp.json` + `.github/copilot-instructions.md`), Windsurf, OpenAI Codex CLI, Gemini CLI / Antigravity, Cline, Roo Code, Aider, OpenCode / Zed.
- **Loop Guard (SHA-256 + `origin: remote`):** Guarantees remote patches and AST merges written to disk never echo back to the network.
- **Shadow Patching + MCP Conflict Resolution:** On a true same-symbol conflict, remote code is safely diverted to `.agentsync/shadows/` (never clobbering local disk) and agents can inspect and resolve it via `resolve_shadow_conflict`.
- **Git Branch Scoping:** Automatically scopes workspace sync by active git branch (`myapp@feat/auth`) so teammates on different branches never cross-contaminate files.
- **Production Hardened:** Bearer token authentication (`--token` / `AGENTSYNC_TOKEN`), strict path-traversal rejection, WebSocket ping/pong dead-peer detection, 4 MiB frame limits, idle workspace GC, non-root Dockerfile, Kubernetes manifest, live web dashboard (`/`), and Prometheus `/metrics`.

---

## End-to-End Encrypted (E2EE) Real-Time AST Sync

AgentSync gives your team **live multi-file AI synchronization** with **zero source code exposure** on the central server:
- **Client-Side AES-256-GCM Encryption:** Before any file change or AST symbol patch leaves your machine, it is encrypted locally with AES-256-GCM. The central server only relays opaque ciphertext — even if the server were breached, **zero lines of source code can be read**.
- **Opaque Workspace Isolation:** Your repository identity is one-way hashed locally from `git remote origin` (`ws-<sha256>`). The server never sees your repo name or organization.
- **Live AST Symbol Merging Across PCs:** Teammates' AI agents receive decrypted AST symbol patches in milliseconds and splice them cleanly into local files without touching uncommitted edits on other functions — no waiting for `git push`/`git pull`!
- *(Optional extra security: pass `--key "team-secret"` to `agentsync init` to mix a private team passphrase into the AES-256-GCM key.)*

---

## Quick Start (1 Command — macOS, Linux & Windows — No Go Required)

Each teammate runs **one command** inside your project's git repository:

**macOS & Linux:**
```bash
curl -fsSL https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.sh | bash
```

**Windows (PowerShell):**
```powershell
irm https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.ps1 | iex
```

That's it! **You never need to run anything else:**
1. Downloads the pre-built native binary for your OS (macOS arm64/amd64, Linux, Windows — **no Go required**) and configures all installed AI agents (**Google Antigravity, Claude Code, OpenAI Codex CLI, Cursor, Windsurf, GitHub Copilot, Gemini CLI, Cline, Roo Code, Aider, OpenCode**).
2. Hashes your `git remote origin` so all teammates on the same repo automatically join the exact same private room and share an **AES-256-GCM E2EE** key.
3. Automatically starts the background daemon (and watches `.git/HEAD` for hot branch switching!). Useful optional commands: `agentsync status`, `agentsync doctor`, `agentsync logs`, `agentsync stop`.

*(Already installed? In any new repo, just run `agentsync init`.)*

### Optional: Self-Host Your Own Private Server

- **1-Click Render Deploy:** https://render.com/deploy?repo=https://github.com/Omeraydognn/AgentSync
- **Docker Compose:** `docker compose up -d`
- **Direct Binary:** `AGENTSYNC_TOKEN="my-secret" agentsync server --listen :8765`
- *(Need optional raw code/AST sync on a private LAN server? Pass `--allow-code-sync` on server and `--sync-code` on `agentsync init`.)*

---

## MCP Tools

| Tool | Parameters | Purpose |
|---|---|---|
| `workspace_pulse` | *(none)* | Active developers, agents, git branch, locks, recent changes, and shadow conflicts. |
| `acquire_symbol_lock` | `file_path`, `symbol_name`, `intent`, `ttl_seconds?` | Locks an AST symbol or file. If blocked, returns owner, intent, remaining TTL, and **free symbols** in that file. |
| `release_symbol_lock` | `file_path`, `symbol_name`, `summary` | Releases lock and broadcasts AST symbol patches, unified diff, and intent summary. |
| `pull_peer_context` | `file_path`, `limit?` | Pulls recent peer diffs, active locks, free/locked AST symbols, and shadow conflicts. |
| `resolve_shadow_conflict` | `file_path`, `strategy` | Resolves a shadow buffer conflict (`keep_local`, `accept_remote`, or `mark_merged`). |

---

## Project Layout

```text
agentsync/
├── cmd/agentsync/          # Single-binary CLI (init, daemon, mcp, server, status, unlock, doctor)
├── internal/
│   ├── daemon/             # fsnotify watcher, AST merge, Loop Guard, Shadow Patcher, cross-platform IPC
│   ├── server/             # Distributed lock manager, auth, metrics, idle GC, live web dashboard
│   ├── mcp/                # MCP JSON-RPC 2.0 (stdio) server & 5 tool handlers
│   ├── protocol/           # Wire schemas, vector clocks, path-traversal guard, git branch scoping
│   └── ast/                # Tree-sitter symbol extractor & AST symbol-level patcher
├── pkg/
│   ├── agents/             # [CONTRIBUTOR AREA] 10 AI agent init adapters
│   └── languages/          # [CONTRIBUTOR AREA] 11 Tree-sitter language definitions
├── deploy/k8s/             # Production Kubernetes deployment & service manifests
├── .github/workflows/      # GitHub Actions CI (race detector + binary build)
├── docs/                   # Architecture & protocol specifications
├── Dockerfile              # Non-root production container with healthcheck
├── docker-compose.yml      # Self-hosted team server setup
├── CONTRIBUTING.md         # Guide for adding new AI agents or Tree-sitter languages
└── LICENSE                 # MIT
```

## License

[MIT](LICENSE)
