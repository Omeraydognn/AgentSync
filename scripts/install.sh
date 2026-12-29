#!/usr/bin/env bash
set -euo pipefail

REPO="https://github.com/Omeraydognn/AgentSync.git"
INSTALL_DIR="${AGENTSYNC_INSTALL_DIR:-/usr/local/bin}"

if ! command -v go >/dev/null 2>&1; then
  echo "Error: Go 1.22+ is required to build agentsync from source."
  echo "Install Go from https://go.dev/dl/ or via: brew install go"
  exit 1
fi

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

echo "Cloning AgentSync..."
git clone --depth 1 "$REPO" "$TMP_DIR/agentsync"
cd "$TMP_DIR/agentsync"

echo "Building agentsync single binary..."
go build -trimpath -ldflags="-s -w" -o "$TMP_DIR/agentsync-bin" ./cmd/agentsync

if [ -w "$INSTALL_DIR" ]; then
  mv "$TMP_DIR/agentsync-bin" "$INSTALL_DIR/agentsync"
else
  echo "Installing into $INSTALL_DIR (may require sudo)..."
  sudo mv "$TMP_DIR/agentsync-bin" "$INSTALL_DIR/agentsync"
fi

echo "Installed: $(agentsync version)"
