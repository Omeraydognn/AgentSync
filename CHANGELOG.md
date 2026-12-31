# Changelog

The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), versions follow [Semantic Versioning](https://semver.org).

## [Unreleased]

Activity needs a server with this version. Everything else works with a 1.5 server, and 1.5 clients can stay in the room.

### Added

- `agentsync map`: a live page that shows who works on which file, shared files, locks, conflicts and recent changes. Its look comes from [Clue](https://github.com/justbiar/clue).
- `agentsync activity on`: lets teammates see which files your Claude Code reads and changes, and that it searches or runs something. Off by default, encrypted, and without commands, search terms or prompts.

## [1.5.0] - 2026-12-31

**Everybody in a room and the server must be on 1.5.** Update the server first. Older clients cannot read the new encryption format.

### Fixed

- Simultaneous edits to one file could swap or lose changes. Every change now carries the version it is based on and is merged three-way.
- Edits made while the daemon was stopped, for example before it was started after a reboot, were never shared. The sync state is now kept in `.agentsync/state/`, together with unresolved conflicts.
- `init`, `create` and `join` reported success without checking. They now wait until the daemon runs and say whether it is connected.
- Changes made while disconnected were lost. They are now queued, acknowledged by the server and sent again after a reconnect, and missed changes are replayed.
- Switching branches or pulling sent the resulting file changes to teammates on the old branch.
- Binary files arrived corrupted. File permissions were reset.
- Every edit became a conflict between teammates whose files have different line endings, as with Git for Windows and a Mac. Text is now compared and merged without regard to them, and each file keeps its own.
- Files in newly created nested folders were not noticed, or only after half a minute. On Windows, many new folders at once could stop change detection.
- A real edit was dropped if it restored earlier content within ten seconds (the former "Loop Guard").
- One slow connection could hold up everybody else in the room.
- A second connection of the same daemon removed its peer entry and locks when the first one ended.
- `agentsync init` reset the server, token and passphrase of an existing setup. Creating or joining another room did not take effect while the daemon was running.
- `--key` was ignored in combination with an invite code.
- The Docker Compose health check always failed.

### Security

- `.env` files, private keys and tool configuration that can run commands are never sent or accepted. Previously `.env` was sent if git did not ignore it.
- Changes that are not encrypted with the room's key are refused.
- Paths into `.git` and through symbolic links are refused.
- Encryption now also authenticates path, sender and version (format `v2`).
- The dashboard escapes all names and has a strict Content-Security-Policy. The token is no longer accepted in the URL, and a server without a token no longer lists its rooms.
- `.agentsync/` contains its own `.gitignore`, so the invite code cannot be committed by accident.
- The server limits connections per IP address for clients without the token (`--max-conns-per-ip`, `--client-ip-header`).
- On Windows the daemon no longer listens on a TCP port that every user of the computer could reach, and which two projects could share.
- The install scripts verify checksums.

### Added

- Function-by-function merges are checked by parsing the result.
- Limits for rooms, locks, history, messages and unregistered connections; graceful server restarts.
- `status` and `workspace_pulse` name teammates whose version is too old to exchange code.
- `status` shows unsent changes, the last error and warnings. `init --developer`, `server --history-mb`, `daemon --log-file` with rotation.
- Linux arm64 binaries and a container image for the server.
- `tools/loadtest`, server tests and end-to-end sync tests.

## Earlier versions

See the [releases page](https://github.com/Omeraydognn/AgentSync/releases).
