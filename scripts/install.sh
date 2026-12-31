#!/usr/bin/env bash
# Installs agentsync on macOS or Linux without sudo:
#   curl -fsSL https://raw.githubusercontent.com/Omeraydognn/AgentSync/main/scripts/install.sh | bash
# With an invite code it also joins the room, from inside your clone of the project:
#   curl -fsSL .../install.sh | bash -s -- ASYNC-XXXX-XXXX-XXXX-XXXX [--server URL --token TOKEN]
#
# AGENTSYNC_INSTALL_DIR  where to put the binary (default: /usr/local/bin if writable, else ~/.local/bin)
# AGENTSYNC_BASE_URL     where to download from (default: the latest GitHub release)
set -euo pipefail

main() {
  local repo="Omeraydognn/AgentSync"
  local base="${AGENTSYNC_BASE_URL:-https://github.com/$repo/releases/latest/download}"
  local start_dir os arch install_dir
  start_dir="$(pwd)"

  if [ -n "${AGENTSYNC_INSTALL_DIR:-}" ]; then
    install_dir="$AGENTSYNC_INSTALL_DIR"
  elif [ -d /usr/local/bin ] && [ -w /usr/local/bin ]; then
    install_dir="/usr/local/bin"
  else
    install_dir="$HOME/.local/bin"
  fi

  os="$(uname -s | tr '[:upper:]' '[:lower:]')"
  arch="$(uname -m)"
  case "$arch" in
    x86_64 | amd64) arch="amd64" ;;
    arm64 | aarch64) arch="arm64" ;;
  esac

  tmp="$(mktemp -d)" # not local: the trap needs it
  trap 'rm -rf "$tmp"' EXIT

  local asset="agentsync_${os}_${arch}.tar.gz"
  echo "Installing agentsync (${os}/${arch})..."
  if curl -fsSL "$base/$asset" -o "$tmp/$asset" 2>/dev/null; then
    verify "$base" "$asset"
    tar -xzf "$tmp/$asset" -C "$tmp" agentsync
  else
    echo "No ready-made binary for ${os}/${arch}; building from source."
    if ! command -v go >/dev/null 2>&1 || ! command -v git >/dev/null 2>&1; then
      echo "Error: that needs git, Go 1.24 or newer (https://go.dev/dl/) and a C compiler." >&2
      exit 1
    fi
    git clone --depth 1 --quiet "https://github.com/$repo.git" "$tmp/src"
    (cd "$tmp/src" && go build -trimpath -ldflags="-s -w" -o "$tmp/agentsync" ./cmd/agentsync)
  fi

  mkdir -p "$install_dir"
  chmod 755 "$tmp/agentsync"
  mv -f "$tmp/agentsync" "$install_dir/agentsync"
  echo "Installed: $("$install_dir/agentsync" version | head -n 1) -> $install_dir/agentsync"
  add_to_path "$install_dir"

  echo
  cd "$start_dir"
  if [ $# -gt 0 ]; then
    "$install_dir/agentsync" join "$@" --binary "$install_dir/agentsync"
  elif git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
    "$install_dir/agentsync" init --binary "$install_dir/agentsync"
  else
    echo "Next, inside your project folder:"
    echo "  Team lead:  agentsync create"
    echo "  Teammates:  agentsync join <INVITE_CODE>"
  fi
}

verify() {
  local want got
  curl -fsSL "$1/checksums.txt" -o "$tmp/checksums.txt"
  want="$(awk -v f="$2" '$2 == f || $2 == "*" f { print $1 }' "$tmp/checksums.txt")"
  if command -v sha256sum >/dev/null 2>&1; then
    got="$(sha256sum "$tmp/$2" | cut -d ' ' -f 1)"
  else
    got="$(shasum -a 256 "$tmp/$2" | cut -d ' ' -f 1)"
  fi
  if [ -z "$want" ] || [ "$want" != "$got" ]; then
    echo "Error: the checksum of $2 is wrong; nothing was installed." >&2
    exit 1
  fi
}

add_to_path() {
  case ":$PATH:" in *":$1:"*) return ;; esac
  local rc changed=""
  for rc in "$HOME/.zshrc" "$HOME/.bashrc" "$HOME/.profile"; do
    if [ -f "$rc" ] && ! grep -qF "$1" "$rc"; then
      # $PATH must reach the file unexpanded.
      # shellcheck disable=SC2016
      printf '\nexport PATH="%s:$PATH"\n' "$1" >>"$rc"
      changed="$changed $rc"
    fi
  done
  echo "Added $1 to your PATH in:${changed:- (nothing, please add it yourself)}. Open a new terminal to use it."
}

# In a function, so that a download that breaks off halfway does not run half a script.
main "$@"
