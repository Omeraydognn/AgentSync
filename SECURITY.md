# Security

## Reporting a vulnerability

Please report it privately with GitHub's [*Report a vulnerability*](https://github.com/Omeraydognn/AgentSync/security/advisories/new) form, not in a public issue. Describe what an attacker can do and how to reproduce it. Never include a real invite code or token.

Only the latest release receives fixes.

## What AgentSync protects against

| Somebody who... | can | cannot |
|---|---|---|
| runs or breaks into the server | see the metadata below; withhold, delay or replay messages; disconnect you | read code, or make your daemon write content that was not encrypted by a member of your room |
| listens on the network | nothing beyond traffic patterns, with `wss://` | read anything |
| knows the room ID but not the invite code | join the room and see metadata, take locks, send noise that is refused | read or change code |
| **has the invite code** | **read all synced files and change them on every member's machine** | write outside the project, into `.git`, or into the protected files listed in the README |
| has another account on your computer | see that the daemon runs | read its configuration or talk to it |

Metadata visible to the server: file paths, symbol names, summaries, lock intents, display names, computer names, branch names, agent names, times, sizes, and SHA-256 hashes of file versions. A hash lets somebody who already has a file confirm that you have the same one.

Agent activity (`agentsync activity on`, off by default) is encrypted. The server sees that a machine shares it, when it changes, and the approximate size.

## How it works

- The invite code has 80 random bits. The room ID and the 256-bit key are derived from it with SHA-256 under different labels; only the first 64 bits of the room hash go to the server. An optional passphrase (`--key`) is mixed into the key.
- Every change is compressed and encrypted with AES-256-GCM. The path, sender, change ID, room and content hashes are authenticated with it, so ciphertext cannot be moved to another file or attributed to somebody else.
- A daemon with a key ignores everything that is not encrypted with it. The server removes plaintext code unless it was started with `--allow-code-sync`.
- Incoming paths must stay inside the project, must not pass through symbolic links, and are checked against the list of protected files.
- Overwritten or deleted local work is kept in `.agentsync/shadows/` and `.agentsync/trash/`, and shared versions of uncommitted files in `.agentsync/state/`. These copies are not encrypted; only you can read them.
- Shared agent activity is encrypted with a separate key derived from the room's key, and room and sender are authenticated with it. The hook reads what Claude Code hands it, keeps only the kind of action, the file, line counts and a hash of the session, and talks to your own daemon only. The daemon removes names of files that are ignored, never synced, or outside the project, also when a link leads there. The server keeps the latest message per machine in memory until it disconnects.
- The team map (`agentsync map`) listens on `127.0.0.1` only. Its data needs a random key that is part of the link, requests with another host name are refused, and the page runs no scripts but its own.
- The daemon listens on a Unix socket in a directory only you can open. On Windows that directory is `%LocalAppData%\AgentSync\run`.

## Known limits

- A server without a token is open to everybody. It limits connections per IP address (200 by default), but somebody with many addresses can still overload it. Set a token for a team server.
- There is no forward secrecy and no way to exclude a single member. When somebody leaves, create a new room.
- Members of a room are trusted. The name shown for a teammate is chosen by them and is not verified.
- Without an invite code (`init --workspace NAME`) and without `--key`, the key is derived from the git remote URL. Anybody who knows the URL can derive it. `agentsync init` prints a warning in that case.
- `agentsync map` passes its link to your browser as a program argument, which other accounts on the same computer may be able to see for a moment. Use `--no-open` on a shared computer. The link gives access to what the map shows, not to code.
- A server could withhold or delay activity, so the map may be out of date. It cannot invent any.
- `--sync-code` turns encryption off. Use it only on a network you trust.
