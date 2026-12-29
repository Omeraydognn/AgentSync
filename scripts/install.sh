#!/usr/bin/env bash
set -euo pipefail

REPO_SLUG="Omeraydognn/AgentSync"
REPO_URL="https://github.com/${REPO_SLUG}.git"
INSTALL_DIR="${AGENTSYNC_INSTALL_DIR:-/usr/local/bin}"
ORIG_DIR="$(pwd)"

OS="$(uname -s | tr '[:upper:]' '[:lower:]')"
RAW_ARCH="$(uname -m)"
case "$RAW_ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) ARCH="$RAW_ARCH" ;;
esac

TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

ASSET="agentsync_${OS}_${ARCH}.tar.gz"
DOWNLOAD_URL="https://github.com/${REPO_SLUG}/releases/latest/download/${ASSET}"

INSTALLED_PREBUILT=false
echo "Installing AgentSync (${OS}/${ARCH})..."
if command -v curl >/dev/null 2>&1; then
  if curl -fsSL "$DOWNLOAD_URL" -o "$TMP_DIR/$ASSET" 2>/dev/null; then
    tar -xzf "$TMP_DIR/$ASSET" -C "$TMP_DIR"
    if [ -f "$TMP_DIR/agentsync" ]; then
      chmod +x "$TMP_DIR/agentsync"
      mv "$TMP_DIR/agentsync" "$TMP_DIR/agentsync-bin"
      INSTALLED_PREBUILT=true
      echo "Downloaded pre-built binary (no Go required)."
    fi
  fi
fi

if [ "$INSTALLED_PREBUILT" = false ]; then
  if ! command -v go >/dev/null 2>&1; then
    echo "Error: Pre-built binary not found for ${OS}/${ARCH} and Go 1.24+ is not installed."
    echo "Install Go from https://go.dev/dl/ or check https://github.com/${REPO_SLUG}/releases"
    exit 1
  fi
  echo "Building AgentSync from source..."
  git clone --depth 1 --quiet "$REPO_URL" "$TMP_DIR/src"
  (cd "$TMP_DIR/src" && go build -trimpath -ldflags="-s -w" -o "$TMP_DIR/agentsync-bin" ./cmd/agentsync)
fi

if [ -w "$INSTALL_DIR" ]; then
  mv "$TMP_DIR/agentsync-bin" "$INSTALL_DIR/agentsync"
else
  echo "Installing into $INSTALL_DIR (may require sudo)..."
  sudo mkdir -p "$INSTALL_DIR"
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
