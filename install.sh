#!/usr/bin/env bash
# Installs ubagent (CLI + embedded web UI) and the tools it drives.
#
#   sudo ./install.sh [--prefix /usr/local] [--service] [--no-deps] [--uninstall]
#
#   Remote: curl -fsSL <raw install.sh url> | sudo bash -s -- --service
#          (UBAGENT_REPO / UBAGENT_REF override the clone source)
#
#   --service    also enable the web UI as a background service (systemd)
#   --no-deps    skip installing system packages
#   --uninstall  remove the service and binary (config/backups are kept)
set -euo pipefail

PREFIX=/usr/local
SERVICE=0
DEPS=1
UNINSTALL=0
MIN_GO="1.22"
REPO="${UBAGENT_REPO:-https://github.com/jerredb/universalbootagent.git}"
REF="${UBAGENT_REF:-main}"

while [ $# -gt 0 ]; do
  case "$1" in
    --prefix) PREFIX="$2"; shift ;;
    --service) SERVICE=1 ;;
    --no-deps) DEPS=0 ;;
    --uninstall) UNINSTALL=1 ;;
    -h|--help) sed -n '2,12p' "${BASH_SOURCE[0]:-$0}" 2>/dev/null; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done

say() { printf '\033[1m==> %s\033[0m\n' "$*"; }
die() { echo "error: $*" >&2; exit 1; }

[ "$(uname -s)" = Linux ] || die "this script is for Linux; on Windows run: go build -o ubagent.exe ./cmd/ubagent"
[ "$(id -u)" -eq 0 ] || die "run as root (sudo ./install.sh)"

HERE="$(cd "$(dirname "${BASH_SOURCE[0]:-.}")" && pwd)"
BIN="$PREFIX/bin/ubagent"

if [ "$UNINSTALL" -eq 1 ]; then
  say "Removing service and binary"
  [ -x "$BIN" ] && "$BIN" service disable 2>/dev/null || true
  rm -f "$BIN"
  echo "Removed. Config and backups under ~/.config/ubagent (or /root/.config/ubagent) were kept."
  exit 0
fi

# ---- system packages -------------------------------------------------------
install_pkgs() {
  if command -v apt-get >/dev/null; then
    apt-get update -qq
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq git curl ca-certificates util-linux efibootmgr parted dosfstools "$@" \
      || die "apt install failed"
    # grub tools are optional (hosts without GRUB)
    DEBIAN_FRONTEND=noninteractive apt-get install -y -qq grub-common grub-efi-amd64-bin >/dev/null 2>&1 || true
  elif command -v dnf >/dev/null; then
    dnf install -y git curl ca-certificates util-linux efibootmgr parted dosfstools "$@"
    dnf install -y grub2-tools >/dev/null 2>&1 || true
  elif command -v pacman >/dev/null; then
    pacman -Sy --noconfirm --needed git curl ca-certificates util-linux efibootmgr parted dosfstools "$@"
    pacman -S --noconfirm --needed grub >/dev/null 2>&1 || true
  elif command -v zypper >/dev/null; then
    zypper --non-interactive install git curl ca-certificates util-linux efibootmgr parted dosfstools "$@"
    zypper --non-interactive install grub2 >/dev/null 2>&1 || true
  elif command -v apk >/dev/null; then
    apk add --no-cache git curl ca-certificates util-linux efibootmgr parted dosfstools "$@"
  else
    die "unsupported package manager; install git, curl, lsblk (util-linux), efibootmgr and Go >= $MIN_GO manually, then re-run with --no-deps"
  fi
}

ver_ge() { [ "$(printf '%s\n%s\n' "$2" "$1" | sort -V | head -n1)" = "$2" ]; }

go_ok() {
  command -v go >/dev/null || return 1
  ver_ge "$(go env GOVERSION | sed 's/^go//; s/[^0-9.].*//')" "$MIN_GO"
}

if [ "$DEPS" -eq 1 ]; then
  say "Installing system packages"
  install_pkgs
fi

# ---- Go toolchain ----------------------------------------------------------
if ! go_ok; then
  [ -x /usr/local/go/bin/go ] && export PATH="/usr/local/go/bin:$PATH"
fi
if ! go_ok; then
  [ "$DEPS" -eq 1 ] || die "Go >= $MIN_GO not found (omit --no-deps to install it)"
  say "Installing Go toolchain"
  case "$(uname -m)" in
    x86_64) GOARCH=amd64 ;; aarch64|arm64) GOARCH=arm64 ;; armv7l) GOARCH=armv6l ;; i?86) GOARCH=386 ;;
    *) die "unsupported architecture $(uname -m)" ;;
  esac
  GOV="$(curl -fsSL 'https://go.dev/VERSION?m=text' | head -n1)"
  [ -n "$GOV" ] || die "could not determine latest Go version"
  TMP="$(mktemp -d)"; trap 'rm -rf "$TMP"' EXIT
  curl -fsSL "https://go.dev/dl/${GOV}.linux-${GOARCH}.tar.gz" -o "$TMP/go.tgz"
  rm -rf /usr/local/go
  tar -C /usr/local -xzf "$TMP/go.tgz"
  export PATH="/usr/local/go/bin:$PATH"
  echo 'export PATH=$PATH:/usr/local/go/bin' > /etc/profile.d/go.sh
fi
go_ok || die "Go >= $MIN_GO still not available"
say "Using $(go version)"

# ---- build (web UI is embedded in the binary) ------------------------------
say "Building ubagent"
if [ ! -f "$HERE/go.mod" ] || [ ! -d "$HERE/cmd/ubagent" ]; then
  # run via "curl | bash": fetch the source
  SRC="$(mktemp -d)"; trap 'rm -rf "$SRC"' EXIT
  say "Cloning $REPO ($REF)"
  git clone -q --depth 1 --branch "$REF" "$REPO" "$SRC" || die "clone failed (private repo? clone it manually and run ./install.sh)"
  HERE="$SRC"
fi
cd "$HERE"
go vet ./... >/dev/null
go test ./... >/dev/null
install -d "$PREFIX/bin"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$BIN.new" ./cmd/ubagent
mv -f "$BIN.new" "$BIN"
say "Installed $BIN"

# a running service keeps the old binary (and old embedded UI) until restarted
if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet ubagent-web 2>/dev/null; then
  say "Restarting ubagent-web to load the new version"
  systemctl restart ubagent-web
fi

# ---- web UI service --------------------------------------------------------
if [ "$SERVICE" -eq 1 ]; then
  say "Enabling web UI service"
  "$BIN" prefs set web.service true
  "$BIN" service status || true
  "$BIN" prefs | grep -E 'web\.(addr|token)' || true
fi

cat <<EOF

Done.
  ubagent chain            show the full boot sequence
  ubagent ui               open the web UI while the client runs
  ubagent prefs set web.service true   run the web UI as a service (or re-run with --service)
Changing commands are dry runs unless --apply is given.
EOF
