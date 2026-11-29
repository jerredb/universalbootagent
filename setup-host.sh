#!/usr/bin/env bash
# One-shot setup for ANY Linux host: checks, installs and configures everything
# so you can immediately open the ubagent web UI (or manage the host from a fleet manager).
#
#   sudo ./setup-host.sh [options]
#
#   --binary PATH    install this prebuilt ubagent instead of building (no Go needed)
#   --listen ADDR    web UI address (default 0.0.0.0:8742 so the fleet manager can reach it;
#                    use 127.0.0.1:8742 to keep it local)
#   --key KEY        optional: pre-set a fleet key. Normally omit it: a fleet manager adopts the
#                    agent and generates the key itself (Fleet tab > Scan > Adopt)
#   --manager        make this host the only fleet manager without asking (merges and demotes
#                    other managers on the subnet); otherwise you are asked at the end
#   --no-manager     do not ask
#   --no-firewall    do not open the port in ufw/firewalld
#   --no-ssh         do not install/enable the SSH server
#
# Safe to re-run: every step checks first and failures of optional steps only warn.
set -uo pipefail

BIN_SRC=""; LISTEN="0.0.0.0:8742"; KEY=""; MANAGER=0; FW=1; SSHD=1; ASK=1
PREFIX=/usr/local; BIN="$PREFIX/bin/ubagent"; MIN_GO="1.22"
REPO="${UBAGENT_REPO:-https://github.com/jerredb/universalbootagent.git}"
REF="${UBAGENT_REF:-main}"
while [ $# -gt 0 ]; do
  case "$1" in
    --binary) BIN_SRC="$2"; shift ;;
    --listen) LISTEN="$2"; shift ;;
    --key) KEY="$2"; shift ;;
    --manager) MANAGER=1 ;;
    --no-manager) ASK=0 ;;
    --no-firewall) FW=0 ;;
    --no-ssh) SSHD=0 ;;
    -h|--help) sed -n '2,15p' "$0"; exit 0 ;;
    *) echo "unknown option: $1" >&2; exit 2 ;;
  esac
  shift
done

OK=(); WARN=(); FAIL=()
say()  { printf '\033[1m==> %s\033[0m\n' "$*"; }
ok()   { OK+=("$*"); printf '  \033[32mok\033[0m   %s\n' "$*"; }
warn() { WARN+=("$*"); printf '  \033[33mwarn\033[0m %s\n' "$*"; }
fail() { FAIL+=("$*"); printf '  \033[31mFAIL\033[0m %s\n' "$*"; }
have() { command -v "$1" >/dev/null 2>&1; }
finish() {
  echo; say "Summary: ${#OK[@]} ok, ${#WARN[@]} warnings, ${#FAIL[@]} failures"
  for w in "${WARN[@]:-}"; do [ -n "$w" ] && echo "  warn: $w"; done
  for f in "${FAIL[@]:-}"; do [ -n "$f" ] && echo "  FAIL: $f"; done
  [ ${#FAIL[@]} -eq 0 ]
  exit $?
}

[ "$(uname -s)" = Linux ] || { echo "Linux only" >&2; exit 1; }
if [ "$(id -u)" -ne 0 ]; then
  have sudo && exec sudo -E bash "$0" "$@"
  echo "run as root" >&2; exit 1
fi

# ---- 1. package manager and packages ---------------------------------------
say "Checking system packages"
PM=""
for p in apt-get dnf pacman zypper apk; do have "$p" && { PM="$p"; break; }; done
pkg() { # pkg <apt> <dnf> <pacman> <zypper> <apk>  (installs; returns non-zero on failure)
  case "$PM" in
    apt-get) DEBIAN_FRONTEND=noninteractive apt-get install -y -qq $1 >/dev/null 2>&1 ;;
    dnf) dnf install -y -q $2 >/dev/null 2>&1 ;;
    pacman) pacman -S --noconfirm --needed $3 >/dev/null 2>&1 ;;
    zypper) zypper --non-interactive install $4 >/dev/null 2>&1 ;;
    apk) apk add --no-cache $5 >/dev/null 2>&1 ;;
    *) return 1 ;;
  esac
}
if [ -z "$PM" ]; then
  warn "no supported package manager found; install git curl util-linux efibootmgr openssh manually"
else
  [ "$PM" = apt-get ] && apt-get update -qq >/dev/null 2>&1
  need() { # need <command> <apt> <dnf> <pacman> <zypper> <apk> [required]
    if have "$1"; then ok "$1 present"; return 0; fi
    if pkg "$2" "$3" "$4" "$5" "$6" && have "$1"; then ok "$1 installed"; return 0; fi
    if [ "${7:-}" = required ]; then fail "could not install $1"; else warn "could not install $1 (optional)"; fi
    return 1
  }
  need curl curl curl curl curl curl required
  need lsblk util-linux util-linux util-linux util-linux util-linux required
  need efibootmgr efibootmgr efibootmgr efibootmgr efibootmgr efibootmgr
  need sfdisk fdisk util-linux util-linux util-linux fdisk
  need mkfs.vfat dosfstools dosfstools dosfstools dosfstools dosfstools
  need parted parted parted parted parted parted
  need git git git git git git
  need sudo sudo sudo sudo sudo sudo
  need os-prober os-prober os-prober os-prober os-prober os-prober
  need mount.cifs cifs-utils cifs-utils cifs-utils cifs-utils cifs-utils   # network folders in the file picker
  need mount.nfs nfs-common nfs-utils nfs-utils nfs-client nfs-utils
  need sshfs sshfs fuse-sshfs sshfs sshfs sshfs
  have grub-install || have grub2-install || pkg "grub-common grub-efi-amd64-bin" grub2-tools grub grub2 grub >/dev/null 2>&1 \
    && ok "GRUB tools present" || warn "GRUB tools not installed (fine on non-GRUB hosts)"
  if [ "$SSHD" -eq 1 ]; then
    need ssh-keygen openssh-client openssh-clients openssh openssh-clients openssh-client
    if ! have sshd && [ ! -x /usr/sbin/sshd ]; then
      pkg openssh-server openssh-server openssh openssh openssh-server || true
    fi
    if have sshd || [ -x /usr/sbin/sshd ]; then
      ok "SSH server present"
      mkdir -p /run/sshd 2>/dev/null
      for u in ssh sshd; do
        if have systemctl && systemctl list-unit-files "$u.service" 2>/dev/null | grep -q "$u.service"; then
          systemctl enable --now "$u" >/dev/null 2>&1 && { ok "SSH server enabled ($u)"; break; }
        fi
      done
    else
      warn "SSH server could not be installed (fleet deploy needs it)"
    fi
  fi
fi

# ---- 2. the ubagent binary -------------------------------------------------
say "Installing ubagent"
go_ok() {
  have go || return 1
  v="$(go env GOVERSION 2>/dev/null | sed 's/^go//; s/[^0-9.].*//')"
  [ -n "$v" ] && [ "$(printf '%s\n%s\n' "$MIN_GO" "$v" | sort -V | head -n1)" = "$MIN_GO" ]
}
install -d "$PREFIX/bin"
if [ -n "$BIN_SRC" ]; then
  if [ -f "$BIN_SRC" ] && install -m 0755 "$BIN_SRC" "$BIN.new" && mv -f "$BIN.new" "$BIN"; then ok "installed $BIN_SRC"; else fail "could not install binary $BIN_SRC"; fi
else
  HERE="$(cd "$(dirname "$0")" && pwd)"
  SRC=""
  if [ -f "$HERE/go.mod" ] && [ -d "$HERE/cmd/ubagent" ]; then
    SRC="$HERE"
  elif have git && git clone -q --depth 1 --branch "$REF" "$REPO" /tmp/ubagent-src 2>/dev/null; then
    SRC=/tmp/ubagent-src
  fi
  if [ -z "$SRC" ]; then
    if [ -x "$BIN" ]; then warn "no source available (private repo?) - keeping installed $BIN; or pass --binary PATH"
    else fail "no source or binary: run from a clone, or copy a built ubagent and use --binary PATH"; finish; fi
  else
    [ -x /usr/local/go/bin/go ] && export PATH="/usr/local/go/bin:$PATH"
    if ! go_ok; then
      case "$(uname -m)" in x86_64) GA=amd64;; aarch64|arm64) GA=arm64;; armv7l) GA=armv6l;; i?86) GA=386;; *) GA="";; esac
      GOV="$(curl -fsSL 'https://go.dev/VERSION?m=text' 2>/dev/null | head -n1)"
      if [ -n "$GA" ] && [ -n "$GOV" ] && curl -fsSL "https://go.dev/dl/${GOV}.linux-${GA}.tar.gz" -o /tmp/go.tgz \
         && rm -rf /usr/local/go && tar -C /usr/local -xzf /tmp/go.tgz; then
        export PATH="/usr/local/go/bin:$PATH"
        echo 'export PATH=$PATH:/usr/local/go/bin' > /etc/profile.d/go.sh
        ok "Go toolchain installed"
      else
        pkg golang-go golang go go go >/dev/null 2>&1
      fi
      rm -f /tmp/go.tgz
    fi
    if go_ok; then
      ok "$(go version)"
      if (cd "$SRC" && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o "$BIN.new" ./cmd/ubagent) && mv -f "$BIN.new" "$BIN"; then
        ok "built and installed $BIN"
      else
        fail "build failed"
      fi
    else
      fail "Go >= $MIN_GO unavailable and could not be installed (use --binary PATH with a prebuilt ubagent)"
    fi
  fi
fi
[ -x "$BIN" ] || finish

# ---- 3. configuration ------------------------------------------------------
say "Configuring ubagent"
"$BIN" prefs set web.addr "$LISTEN" >/dev/null 2>&1 && ok "web.addr = $LISTEN" || warn "could not set web.addr"
[ -n "$KEY" ] && { "$BIN" prefs set fleet.key "$KEY" >/dev/null 2>&1 && ok "fleet key set" || warn "could not set fleet key"; }
[ "$MANAGER" -eq 1 ] && { "$BIN" prefs set fleet.manager true >/dev/null 2>&1 && ok "fleet manager enabled" || warn "could not enable fleet manager"; }
case "$LISTEN" in 127.*|localhost*) ;; *) [ -z "$KEY" ] && ok "no key needed: the agent refuses remote requests until a fleet manager adopts it (Fleet tab > Scan > Adopt)" ;; esac
if have systemctl && [ -d /run/systemd/system ]; then
  if "$BIN" service enable >/dev/null 2>&1 || "$BIN" prefs set web.service true >/dev/null 2>&1; then
    ok "background service enabled"; systemctl restart ubagent-web >/dev/null 2>&1
  else
    fail "could not enable the service"
  fi
else
  # no systemd (container, minimal host): run it detached instead
  pgrep -f "ubagent serve" >/dev/null 2>&1 && kill $(pgrep -f "ubagent serve") 2>/dev/null
  nohup "$BIN" serve >/var/log/ubagent.log 2>&1 &
  warn "no systemd: started 'ubagent serve' in the background (log: /var/log/ubagent.log); it will not survive a reboot"
fi

# ---- 4. firewall -----------------------------------------------------------
PORT="${LISTEN##*:}"
if [ "$FW" -eq 1 ]; then
  case "$LISTEN" in 127.*|localhost*) ;; *)
    if have ufw && ufw status 2>/dev/null | grep -q "Status: active"; then
      ufw allow "$PORT/tcp" >/dev/null 2>&1 && ok "ufw: opened $PORT/tcp" || warn "ufw rule failed"
    elif have firewall-cmd && firewall-cmd --state >/dev/null 2>&1; then
      firewall-cmd --permanent --add-port="$PORT/tcp" >/dev/null 2>&1 && firewall-cmd --reload >/dev/null 2>&1 && ok "firewalld: opened $PORT/tcp" || warn "firewalld rule failed"
    else
      ok "no active firewall to configure"
    fi ;;
  esac
fi

# ---- 5. verify -------------------------------------------------------------
say "Verifying"
HOSTPORT="127.0.0.1:$PORT"
up=0
for _ in $(seq 1 15); do
  if curl -fsS -m 2 "http://$HOSTPORT/api/hello" >/dev/null 2>&1; then up=1; break; fi
  sleep 1
done
if [ $up -eq 1 ]; then
  ok "web UI answers on $HOSTPORT"
else
  fail "web UI did not answer on $HOSTPORT (try: journalctl -u ubagent-web -n 30)"
fi
[ -d /sys/firmware/efi ] && ok "firmware: UEFI" || ok "firmware: BIOS/legacy"
"$BIN" chain >/dev/null 2>&1 && ok "boot sequence readable" || warn "'ubagent chain' reported a problem"

IP="$(hostname -I 2>/dev/null | awk '{print $1}')"
echo
[ $up -eq 1 ] && echo "Open the web UI:  http://${IP:-this-host}:$PORT/"

# ---- 6. fleet manager role -------------------------------------------------
if [ "$MANAGER" -eq 0 ] && [ "$ASK" -eq 1 ] && [ -r /dev/tty ] && [ -t 1 ]; then
  printf '\nWill this host be the new and only fleet manager? Other managers on the subnet will be\nmerged into it and demoted. [y/N] '
  read -r ans </dev/tty; case "$ans" in y|Y|yes|YES) MANAGER=1 ;; esac
fi
if [ "$MANAGER" -eq 1 ] && [ $up -eq 1 ]; then
  say "Becoming the only fleet manager"
  if "$BIN" fleet takeover --apply; then ok "this host is the only fleet manager"; else warn "takeover incomplete (see above); retry: $BIN fleet takeover --apply"; fi
fi
finish
