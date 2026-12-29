#!/usr/bin/env bash
set -euo pipefail

REPO="https://github.com/Omeraydognn/AgentSync.git"
INSTALL_DIR="${AGENTSYNC_INSTALL_DIR:-/usr/local/bin}"
ORIG_DIR="$(pwd)"

if ! command -v go >/dev/null 2>&1; then
  echo "Error: Go 1.24+ is required to build agentsync from source."
  echo "Install Go from https://go.dev/dl/ or via: brew install go"
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Installing AgentSync..."
git clone --depth 1 --quiet "$REPO" "$TMP_DIR/agentsync"
(cd "$TMP_DIR/agentsync" && go build -trimpath -ldflags="-s -w" -o "$TMP_DIR/agentsync-bin" ./cmd/agentsync)

if [ -w "$INSTALL_DIR" ]; then
  mv "$TMP_DIR/agentsync-bin" "$INSTALL_DIR/agentsync"
else
  echo "Installing into $INSTALL_DIR (may require sudo)..."
  sudo mv "$TMP_DIR/agentsync-bin" "$INSTALL_DIR/agentsync"
fi

echo "Installed: $(agentsync version | head -n 1)"

# If run inside a git repository, automatically initialize AgentSync for this project!
if [ -d "$ORIG_DIR/.git" ] || git -C "$ORIG_DIR" rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo ""
  echo "Git repository detected in $ORIG_DIR — configuring your AI agents automatically..."
  (cd "$ORIG_DIR" && agentsync init)
else
  echo ""
  echo "Next: cd into any git repository and run:  agentsync init"
fi
