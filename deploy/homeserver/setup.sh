#!/usr/bin/env bash
#
# setup.sh - interactive installer / updater for the umbralink homeserver.
#
# Brings a Diet-PI / Debian homeserver to the state described in
# README.md (this directory): umbralink running as
# a systemd user service with in-process Let's Encrypt (ACME HTTP-01) and a
# locked-down ufw firewall.
#
# How it works:
#   * configuration lives in .env next to this script (see .env.template);
#   * a fresh umbralink binary is built from the repository and transferred
#     to the homeserver - re-running this script IS the update mechanism
#     (the binary is only transferred when its sha256 differs);
#   * every step first checks the live state against the expected state and
#     asks for confirmation before applying each actual change.
#
# Usage:
#   ./deploy/homeserver/setup.sh [-y|--yes] [--skip-build] [--no-verify]
#
set -euo pipefail

# --- paths and options -------------------------------------------------------

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
ENV_FILE="$SCRIPT_DIR/.env"
ENV_TEMPLATE="$SCRIPT_DIR/.env.template"
BUILD_DIR="$SCRIPT_DIR/.build"
SECRETS_DIR="$SCRIPT_DIR/.secrets"
WORK="$(mktemp -d)"

trap 'rm -rf "$WORK"' EXIT

ASSUME_YES=0
SKIP_BUILD=0
NO_VERIFY=0

usage() { awk 'NR == 1 { next } /^#/ { sub(/^#[ ]?/, ""); print; next } { exit }' "$0"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    -y|--yes)       ASSUME_YES=1; shift ;;
    --skip-build)   SKIP_BUILD=1; shift ;;
    --no-verify)    NO_VERIFY=1; shift ;;
    -h|--help)      usage; exit 0 ;;
    *) echo "unknown option: $1 (try --help)" >&2; exit 2 ;;
  esac
done

if [[ ! -f "$REPO_ROOT/go.mod" ]]; then
  echo "error: cannot find the umbralink repository (go.mod) at $REPO_ROOT" >&2
  exit 1
fi

# --- output helpers -----------------------------------------------------------

if [[ -t 1 ]]; then
  C_RED=$'\033[31m'; C_GREEN=$'\033[32m'; C_YELLOW=$'\033[33m'
  C_CYAN=$'\033[36m'; C_BOLD=$'\033[1m'; C_RST=$'\033[0m'
else
  C_RED=""; C_GREEN=""; C_YELLOW=""; C_CYAN=""; C_BOLD=""; C_RST=""
fi

info() { printf '%s\n' "${C_CYAN}»${C_RST} $*"; }
ok()   { printf '%s\n' "${C_GREEN}✓${C_RST} $*"; }
warn() { printf '%s\n' "${C_YELLOW}⚠ $*${C_RST}" >&2; }
die()  { printf '%s\n' "${C_RED}✗ error: $*${C_RST}" >&2; exit 1; }

CHANGED=0
SKIPPED=0

# plan <description> - announce a planned change; returns 1 if the user
# skips it (or 0 immediately under --yes).
plan() {
  info "planned change: $1"
  if [[ $ASSUME_YES == 1 ]]; then return 0; fi
  local ans
  printf '%s' "${C_BOLD}    apply? [Y/n]:${C_RST} "
  read -r ans || die "no input for the confirm prompt (stdin closed?)"
  case "${ans:-Y}" in
    [nN]*) warn "skipped: $1"; SKIPPED=$((SKIPPED + 1)); return 1 ;;
    *)     return 0 ;;
  esac
}

done_change() { CHANGED=$((CHANGED + 1)); ok "applied: $1"; }

local_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum | awk '{print $1}'
  else shasum -a 256 | awk '{print $1}'; fi
}

# --- load .env ----------------------------------------------------------------
#
# The .env file is parsed line by line, NOT sourced (executed): a line must
# be "KEY=VALUE" (uppercase key) - comments and blank lines are skipped,
# anything else is warned about and ignored. The file is therefore plain
# data, so a hand-edited or compromised file cannot run code in this script.
# Every value that later crosses into a remote (root) shell is validated
# below, the same way SERVER_NAME/DOMAIN are (see the checks after the
# defaults).

if [[ ! -f "$ENV_FILE" ]]; then
  cp "$ENV_TEMPLATE" "$ENV_FILE"
  ok "created $ENV_FILE from .env.template - edit it any time to change defaults"
fi

load_env() {
  local line key value
  while IFS= read -r line || [[ -n "$line" ]]; do
    [[ -z "${line//[[:space:]]/}" ]] && continue
    [[ "$line" =~ ^[[:space:]]*# ]] && continue
    if [[ ! "$line" =~ ^[[:space:]]*([A-Z][A-Z0-9_]*)=(.*)$ ]]; then
      warn "ignoring malformed line in ${ENV_FILE}: ${line}"
      continue
    fi
    key="${BASH_REMATCH[1]}"
    value="${BASH_REMATCH[2]}"
    # Only the documented keys may be set from .env; otherwise a planted file
    # could overwrite PATH/IFS/BASH_ENV and execute code.
    case "$key" in
      SSH_HOST|SSH_PORT|SSH_USER|SSH_KEY_PATH|TARGET_USER|DOMAIN|ACME_EMAIL|SERVER_NAME|LISTEN_ADDR|HTTP3_PORT|ACME_HTTP_PORT|SUBNET|LOCAL_IP|KEY_EXPIRY|MAX_SESSIONS|WEBUI_LISTEN|LAN_CIDR|TARGET_ARCH) ;;
      *) warn "ignoring unknown key in ${ENV_FILE}: ${key}"; continue ;;
    esac
    # strip one pair of matching quotes, if present
    if [[ "${#value}" -ge 2 && "$value" == \"*\" && "$value" == *\" ]]; then
      value="${value#\"}"; value="${value%\"}"
    elif [[ "${#value}" -ge 2 && "$value" == \'*\' && "$value" == *\' ]]; then
      value="${value#\'}"; value="${value%\'}"
    fi
    printf -v "$key" '%s' "$value"
  done < "$ENV_FILE"
}

load_env

for var in SSH_HOST SSH_USER DOMAIN ACME_EMAIL SERVER_NAME TARGET_ARCH LAN_CIDR; do
  if [[ -z "${!var:-}" ]]; then
    read -r -p "Enter ${var} (required): " v || die "no input for $var"
    [[ -n "$v" ]] || die "$var must not be empty"
    printf -v "$var" '%s' "$v"
  fi
done

SSH_PORT="${SSH_PORT:-22}"
SSH_KEY_PATH="${SSH_KEY_PATH:-}"
TARGET_USER="${TARGET_USER:-umbralink}"
LISTEN_ADDR="${LISTEN_ADDR:-0.0.0.0:8443}"
HTTP3_PORT="${HTTP3_PORT:-8443}"
ACME_HTTP_PORT="${ACME_HTTP_PORT:-80}"
SUBNET="${SUBNET:-127.0.42.0/24}"
LOCAL_IP="${LOCAL_IP:-127.0.42.1}"
KEY_EXPIRY="${KEY_EXPIRY:-90d}"
MAX_SESSIONS="${MAX_SESSIONS:-}"
WEBUI_LISTEN="${WEBUI_LISTEN:-127.0.0.1:7243}"
LAN_CIDR="${LAN_CIDR:-}"
TARGET_ARCH="${TARGET_ARCH:-arm64}"

case "$TARGET_ARCH" in arm64|amd64) ;;
  *) die "TARGET_ARCH must be arm64 or amd64 (got: $TARGET_ARCH)" ;;
esac

if ! [[ "$SERVER_NAME" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]]; then
  die "SERVER_NAME must match ^[a-z0-9][a-z0-9-]{0,62}$ (got: $SERVER_NAME)"
fi

if ! [[ "$DOMAIN" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$ ]]; then
  die "DOMAIN must be a fully-qualified domain name (got: $DOMAIN)"
fi

# TARGET_USER is interpolated into root commands on the remote box (useradd,
# sudo -u, chown, systemd units) - validate it like the other values that
# cross into a remote shell: a strict POSIX user name with a length cap.
if ! [[ "$TARGET_USER" =~ ^[a-z_][a-z0-9_-]{0,30}[a-z0-9_]$ ]]; then
  die "TARGET_USER must be a valid POSIX user name, 2-32 chars (got: $TARGET_USER)"
fi

# Validate every remaining value that is interpolated into commands, sed,
# systemd unit files or generated YAML. The .env file is plain data, so every
# consumer must treat each value as untrusted input.
if ! [[ "$HTTP3_PORT" =~ ^[0-9]{1,5}$ ]] || (( 10#$HTTP3_PORT < 1 || 10#$HTTP3_PORT > 65535 )); then
  die "HTTP3_PORT must be an integer 1-65535 (got: $HTTP3_PORT)"
fi
if ! [[ "$ACME_HTTP_PORT" =~ ^[0-9]{1,5}$ ]] || (( 10#$ACME_HTTP_PORT < 1 || 10#$ACME_HTTP_PORT > 65535 )); then
  die "ACME_HTTP_PORT must be an integer 1-65535 (got: $ACME_HTTP_PORT)"
fi
# NB: in bash ERE a backslash-escaped bracket inside [...] (the old
# [A-Za-z0-9.:\[\]-]) makes the whole class match nothing, so every
# address was rejected. A ']' in first position and an unescaped '['
# are literal, and a '-' last is literal too.
if ! [[ "$LISTEN_ADDR" =~ ^[]A-Za-z0-9.:[-]+$ ]]; then
  die "LISTEN_ADDR must be a host:port address without shell metacharacters (got: $LISTEN_ADDR)"
fi
if [[ "$WEBUI_LISTEN" != "off" ]] && ! [[ "$WEBUI_LISTEN" =~ ^[]A-Za-z0-9.:[-]+$ ]]; then
  die "WEBUI_LISTEN must be a host:port address without shell metacharacters, or off (got: $WEBUI_LISTEN)"
fi
if ! [[ "$SUBNET" =~ ^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}/[0-9]{1,2}$ ]]; then
  die "SUBNET must be an IPv4 CIDR a.b.c.d/N (got: $SUBNET)"
fi
if ! [[ "$LOCAL_IP" =~ ^[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}\.[0-9]{1,3}$ ]]; then
  die "LOCAL_IP must be an IPv4 address (got: $LOCAL_IP)"
fi
if ! [[ "$KEY_EXPIRY" =~ ^[0-9]+[smhdw]?([0-9]+[smhdw])?$ ]]; then
  die "KEY_EXPIRY must be a duration like 90d or 24h (got: $KEY_EXPIRY)"
fi
if [[ -n "$MAX_SESSIONS" && ! "$MAX_SESSIONS" =~ ^[0-9]+$ ]]; then
  die "MAX_SESSIONS must be empty or a non-negative integer (got: $MAX_SESSIONS)"
fi
if ! [[ "$ACME_EMAIL" =~ ^[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}$ ]]; then
  die "ACME_EMAIL must be a valid email address (got: $ACME_EMAIL)"
fi

# LAN_CIDR is interpolated into `ufw allow from <CIDR> ...` commands that run
# as root on the remote box - validate strict IPv4 CIDR syntax (octet ranges,
# prefix 0-32, no host bits) so the value cannot inject command text.
if ! [[ "$LAN_CIDR" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})/([0-9]{1,2})$ ]]; then
  die "LAN_CIDR must be an IPv4 network address with prefix, a.b.c.d/N (got: $LAN_CIDR)"
fi
LAN_OCTETS=("${BASH_REMATCH[@]:1:4}")
LAN_PREFIX="${BASH_REMATCH[5]}"
for octet in "${LAN_OCTETS[@]}"; do
  if (( 10#$octet > 255 )); then
    die "LAN_CIDR has an octet above 255 (got: $LAN_CIDR)"
  fi
done
if (( 10#$LAN_PREFIX > 32 )); then
  die "LAN_CIDR prefix must be 0-32 (got: $LAN_CIDR)"
fi
if (( 10#$LAN_PREFIX < 32 )); then
  # A CIDR names a network: the bits below the prefix must be zero.
  LAN_ADDR=$(( (10#${LAN_OCTETS[0]} << 24) | (10#${LAN_OCTETS[1]} << 16) | (10#${LAN_OCTETS[2]} << 8) | 10#${LAN_OCTETS[3]} ))
  LAN_HOSTMASK=$(( (1 << (32 - 10#$LAN_PREFIX)) - 1 ))
  if (( (LAN_ADDR & LAN_HOSTMASK) != 0 )); then
    die "LAN_CIDR has host bits set - use the network address (got: $LAN_CIDR)"
  fi
fi

# shellcheck disable=SC2153 # SSH_HOST & co. are set from the parsed .env
SSH_TARGET="$SSH_USER@$SSH_HOST"

# --- build the binary locally ---------------------------------------------------

BUILD_BIN="$BUILD_DIR/umbralink-linux-$TARGET_ARCH"
VERSION=""
BIN_SHA=""

build_binary() {
  if [[ $SKIP_BUILD == 1 ]]; then
    [[ -f "$BUILD_BIN" ]] || die "--skip-build: no previous build at $BUILD_BIN"
    ok "reusing previous build: $BUILD_BIN"
  else
    command -v go >/dev/null 2>&1 || die "go not found on PATH - install Go or re-run with --skip-build"
    info "building umbralink for linux/$TARGET_ARCH (headless, -tags nogui) ..."
    VERSION="$(sed -n 's/.*Version = "\([^"]*\)".*/\1/p' "$REPO_ROOT/internal/version/version.go" | head -n1)"
    VERSION="${VERSION:-0.1.0}"
    mkdir -p "$BUILD_DIR"
    ( cd "$REPO_ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH="$TARGET_ARCH" \
        go build -tags nogui \
        -ldflags "-s -w -X github.com/zeront4e/umbralink/internal/version.Version=$VERSION" \
        -o "$BUILD_BIN" ./cmd/umbralink ) || die "build failed"
    ok "built $BUILD_BIN (version $VERSION)"
  fi
  BIN_SHA="$(local_sha256 < "$BUILD_BIN")"
}

# --- ssh / remote helpers ---------------------------------------------------------

SSH_ARGS=(-o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 -o ServerAliveInterval=30 -p "$SSH_PORT")
SSH_PASS=""
SUDO_PASS=""
ASKPASS_TMP=""

# remote_exec <command> - run a command string on the homeserver as SSH_USER.
# Local stdin is passed through (ssh does this), which remote_sudo relies on.
remote_exec() {
  # $1 is a command string for the *remote* shell (expands there, not here).
  # shellcheck disable=SC2029
  if [[ -n "$SSH_PASS" ]]; then
    SSHPASS="$SSH_PASS" sshpass -e ssh "${SSH_ARGS[@]}" "$SSH_TARGET" "$1"
  else
    ssh "${SSH_ARGS[@]}" "$SSH_TARGET" "$1"
  fi
}

remote_exec_quiet() { remote_exec "$1" >/dev/null 2>&1; }

# remote_sudo <command> - run a command as root. The command is fed to the
# remote bash via stdin (password line first, when sudo needs one), which
# keeps local quoting completely out of the picture.
remote_sudo() {
  if [[ -n "$SUDO_PASS" ]]; then
    { printf '%s\n' "$SUDO_PASS"; printf '%s\n' "$1"; } | remote_exec "sudo -S -p '' bash"
  else
    printf '%s\n' "$1" | remote_exec "sudo -n -p '' bash"
  fi
}

# remote_as_user <command> - run a command as the service user ($TARGET_USER).
# Everything under $UM_HOME is readable only by root or the service user
# itself (0700 home), so state checks that read those files go through here:
# it goes through root (so it works with password sudo too), but the command
# runs as the service user. The command is fed via a quoted heredoc, which
# keeps all quoting (pipes, single quotes, ...) exactly as written.
remote_as_user() {
  local script
  script="exec sudo -u $TARGET_USER bash <<'UMBRALINK_CMD'
$1
UMBRALINK_CMD"
  remote_sudo "$script"
}

# write_remote_file <path> <local-file> <mode> - base64-transfer a local file
# to the homeserver atomically (temp file + mv), owned by the service user.
write_remote_file() {
  local path=$1 local_file=$2 mode=$3 b64
  b64="$(base64 < "$local_file" | tr -d '\n')"
  # Create a root-owned temp file with mktemp (never a predictable path in
  # the user-writable state directory, which could be pre-planted as a
  # symlink), write into it, then atomically rename over the destination.
  remote_sudo "set -e; dir=\$(dirname '$path'); install -d -m 0700 -o $TARGET_USER -g $TARGET_USER \"\$dir\"; tmp=\$(mktemp \"\$dir/.umbralink.XXXXXX\"); echo '$b64' | base64 -d > \"\$tmp\"; chmod $mode \"\$tmp\"; chown $TARGET_USER:$TARGET_USER \"\$tmp\"; mv -f \"\$tmp\" '$path'"
}

# Must always return 0: with set -e a failing command inside the EXIT trap
# would override the script's exit status.
cleanup_ssh() {
  if [[ -n "$ASKPASS_TMP" ]]; then rm -f "$ASKPASS_TMP"; fi
  return 0
}
trap 'rm -rf "$WORK"; cleanup_ssh' EXIT

connect() {
  info "connecting to $SSH_TARGET:$SSH_PORT ..."

  if [[ -n "$SSH_KEY_PATH" ]]; then
    [[ -f "$SSH_KEY_PATH" ]] || die "SSH key not found: $SSH_KEY_PATH"
    SSH_ARGS+=(-i "$SSH_KEY_PATH")
    local needs_pass="n"
    if [[ $ASSUME_YES != 1 ]]; then
      read -r -p "  does the key need a passphrase? [y/N] " needs_pass || needs_pass="n"
    fi
    if [[ "$needs_pass" =~ ^[yY]$ ]]; then
      local key_pass=""
      read -rs -p "  key passphrase: " key_pass || key_pass=""
      echo
      ASKPASS_TMP="$(mktemp)"
      cat > "$ASKPASS_TMP" <<'EOF'
#!/bin/sh
printf '%s\n' "$UMBRALINK_SSH_PASS"
EOF
      chmod 0700 "$ASKPASS_TMP"
      # Pass the secret through the environment (not interpolated into the
      # script) so quotes/backticks/$(...) in it cannot execute.
      export UMBRALINK_SSH_PASS="$key_pass"
      export SSH_ASKPASS="$ASKPASS_TMP" SSH_ASKPASS_REQUIRE=force DISPLAY=:0
    fi
  else
    command -v sshpass >/dev/null 2>&1 || die "sshpass is required for password authentication (apt install sshpass / brew install sshpass)"
    read -rs -p "SSH password for $SSH_TARGET:$SSH_PORT: " SSH_PASS || die "no input for the SSH password prompt (stdin closed?)"
    echo
    [[ -n "$SSH_PASS" ]] || die "no SSH password given"
  fi

  local out
  # shellcheck disable=SC2016 # single quotes on purpose: expands on the remote side
  out="$(remote_exec '. /etc/os-release 2>/dev/null; echo connected as $(whoami) on ${PRETTY_NAME:-unknown linux}')" \
    || die "cannot connect to $SSH_TARGET (bad host/port/user/credentials?)"
  ok "$out"

  if remote_exec_quiet 'sudo -n true'; then
    SUDO_PASS=""
    ok "sudo is passwordless"
  else
    while :; do
      local p
      read -rs -p "sudo password for $SSH_USER (empty to retry passwordless): " p || die "no input for the sudo prompt (stdin closed?)"
      echo
      if [[ -z "$p" ]]; then
        if remote_exec_quiet 'sudo -n true'; then SUDO_PASS=""; ok "sudo is passwordless"; break
        else warn "sudo still requires a password - try again"; fi
      else
        if remote_sudo 'true' >/dev/null 2>&1; then SUDO_PASS="$p"; ok "sudo access confirmed"; break
        else warn "sudo password rejected - try again"; fi
      fi
    done
  fi
}

# --- step framework ----------------------------------------------------------------

UM_HOME=""
UM_UID=""
STATE_DIR=""
BIN_REMOTE=""
CFG=""
UNIT_FILE=""

step() { # $1 = number, $2 = title, $3 = function name
  printf '%s\n' "${C_BOLD}━━ Step $1/12: $2 ${C_RST}"
  "$3"
}

# 1 - base system packages
step_packages() {
  local missing=() p
  for p in dbus-daemon dbus libpam-systemd ufw; do
    remote_exec_quiet "dpkg -s '$p' >/dev/null 2>&1" || missing+=("$p")
  done
  if [[ ${#missing[@]} -eq 0 ]]; then ok "all required packages are installed"; return; fi
  plan "apt-get update && apt-get install -y ${missing[*]}" || return
  remote_sudo "export DEBIAN_FRONTEND=noninteractive; apt-get update -qq && apt-get install -y ${missing[*]}" \
    || die "package installation failed"
  done_change "installed: ${missing[*]}"
}

# 2 - system D-Bus (loginctl needs it)
step_dbus() {
  if remote_exec_quiet '[ -S /run/dbus/system_bus_socket ]'; then
    ok "system D-Bus socket is present"
    return
  fi
  plan "start the system D-Bus daemon (unit files from the dbus-daemon package)" || return
  remote_sudo "systemctl daemon-reload && systemctl start dbus" || die "dbus failed to start"
  done_change "system D-Bus started"
}

# 3 - systemd-logind (DietPi masks it on headless images)
step_logind() {
  local state
  state="$(remote_exec 'systemctl is-active systemd-logind.service 2>/dev/null' || true)"
  if [[ "$state" == "active" ]]; then ok "systemd-logind is active"; return; fi
  plan "unmask + enable systemd-logind.service (DietPi masks it on headless images)" || return
  remote_sudo "systemctl unmask systemd-logind.service 2>/dev/null || true; systemctl enable --now systemd-logind.service" \
    || die "systemd-logind failed to start"
  done_change "systemd-logind unmasked and started"
}

# 4 - service user
step_user() {
  if remote_exec_quiet "id -u $TARGET_USER >/dev/null 2>&1"; then
    ok "user $TARGET_USER exists"
  else
    # Later steps all depend on this user existing - a skip is a hard stop.
    plan "create user $TARGET_USER (nologin shell, with home directory)" \
      || die "cannot continue: user $TARGET_USER does not exist and creating it was skipped"
    remote_sudo "useradd --create-home --shell /usr/sbin/nologin $TARGET_USER" || die "useradd failed"
    done_change "user $TARGET_USER created"
  fi
  # The service private state and home must not be readable by other local
  # users (the join token is printed to the service log).
  remote_sudo "chmod 0700 \"\$(getent passwd $TARGET_USER | cut -d: -f6)\"" || warn "could not tighten the home directory permissions"
  UM_HOME="$(remote_exec "getent passwd $TARGET_USER | cut -d: -f6")" || die "cannot determine $TARGET_USER's home directory"
  UM_UID="$(remote_exec "id -u $TARGET_USER")" || die "cannot determine $TARGET_USER's uid"
  [[ -n "$UM_HOME" && -n "$UM_UID" ]] || die "cannot determine $TARGET_USER's home directory/uid"
  STATE_DIR="$UM_HOME/.local/state/umbralink"
  BIN_REMOTE="$UM_HOME/.local/bin/umbralink"
  CFG="$STATE_DIR/configuration.yml"
  UNIT_FILE="$UM_HOME/.config/systemd/user/umbralink.service"
}

# 5 - lingering + user manager
step_usermanager() {
  local v
  v="$(remote_exec "loginctl show-user $TARGET_USER -p Linger 2>/dev/null" || true)"
  if [[ "$v" == "Linger=yes" ]]; then ok "lingering is enabled"
  else
    plan "enable lingering for $TARGET_USER (user service starts at boot)" || return
    remote_sudo "loginctl enable-linger $TARGET_USER" || die "enable-linger failed"
    done_change "lingering enabled"
  fi

  v="$(remote_exec "systemctl is-active user@$UM_UID.service 2>/dev/null" || true)"
  if [[ "$v" == "active" ]]; then ok "user manager user@$UM_UID.service is active"
  else
    plan "start the user manager user@$UM_UID.service" || return
    remote_sudo "systemctl start user@$UM_UID.service" || die "user manager failed to start"
    done_change "user manager started"
  fi

  if remote_exec_quiet "[ -d /run/user/$UM_UID ]"; then ok "/run/user/$UM_UID exists"
  else
    plan "create /run/user/$UM_UID (0700, owned by $TARGET_USER)" || return
    remote_sudo "mkdir -p -m 0700 -o $TARGET_USER /run/user/$UM_UID" || die "mkdir /run/user failed"
    done_change "/run/user/$UM_UID created"
  fi
}

# 6 - binary transfer / update
step_binary() {
  # NB: everything under $UM_HOME is read as the service user
  # (remote_as_user): the SSH user has no read access to that home (0700).
  local remote_sha
  remote_sha="$(remote_as_user "sha256sum '$BIN_REMOTE' 2>/dev/null | cut -d' ' -f1" || true)"
  if [[ "$remote_sha" == "$BIN_SHA" ]]; then
    ok "binary is up to date (sha256 $BIN_SHA)"
    return
  fi
  plan "transfer umbralink $VERSION (linux/$TARGET_ARCH, sha256 $BIN_SHA) to $BIN_REMOTE" || return

  # Plain ssh exec pipe instead of scp: minimal images (Diet-PI) often lack
  # the SFTP subsystem (needed by modern `scp`), and the exec channel always
  # works. The upload path is created with mktemp (0700/0600, unpredictable
  # name) and installed from there as root, so a local user cannot race a
  # predictable /tmp path between the upload and the privileged install.
  remote_tmp="$(remote_exec 'umask 077; mktemp -t umbralink.upload.XXXXXX')" \
    || die "could not create a temporary upload file on $SSH_TARGET"

  # Keep the last line: a login banner/motd may precede the path.
  remote_tmp="${remote_tmp##*$'\n'}"

  [[ "$remote_tmp" == /tmp/umbralink.upload.* ]] \
    || die "unexpected temporary upload path from $SSH_TARGET: $remote_tmp"

  # shellcheck disable=SC2002 # cat pipes the file into ssh's stdin
  cat "$BUILD_BIN" | remote_exec "cat > '$remote_tmp' && chmod 0600 '$remote_tmp'" \
    || die "binary transfer to $SSH_TARGET:$remote_tmp failed"

  remote_sudo "install -d -m 0755 -o $TARGET_USER -g $TARGET_USER '$UM_HOME/.local/bin' && install -d -m 0700 -o $TARGET_USER -g $TARGET_USER '$STATE_DIR' \
    && install -m 0755 '$remote_tmp' '$BIN_REMOTE' \
    && chown $TARGET_USER:$TARGET_USER '$BIN_REMOTE' \
    && rm -f '$remote_tmp'" || die "binary installation failed"

  remote_sha="$(remote_as_user "sha256sum '$BIN_REMOTE' | cut -d' ' -f1" || true)"
  [[ "$remote_sha" == "$BIN_SHA" ]] || die "installed binary checksum mismatch"
  remote_sudo "sudo -u $TARGET_USER '$BIN_REMOTE' --help >/dev/null" || die "remote smoke test (umbralink --help) failed"
  done_change "installed umbralink $VERSION at $BIN_REMOTE"
}

# extract_top_block <key> - awk: print the top-level YAML block for <key>
# (from the "key:" line until the next non-indented, non-comment line).
extract_top_block() {
  awk -v k="$1" '
    $0 ~ "^" k ":" { inb = 1; print; next }
    inb && /^[^ \t#]/ { exit }
    inb { print }
  '
}

# render_config - write the desired configuration.yml to $WORK/config.yml
# (join path + any existing clients:/services: sections are preserved).
PRESERVED_CLIENTS=""
PRESERVED_SERVICES=""

render_config() { # $1 = join token
  local token=$1
  {
    echo "# umbralink server configuration (managed by deploy/homeserver/setup.sh)"
    echo "# On updates the join-path and the clients:/services: sections are preserved."
    echo "server:"
    echo "  name: ${SERVER_NAME}"
    echo "  listen: ${LISTEN_ADDR}"
    echo "  subnet: ${SUBNET}"
    echo "  local-ip: ${LOCAL_IP}"
    echo "  key-expiry: ${KEY_EXPIRY}"
    echo "  join-path: ${token}"
    echo "  tls:"
    echo "    acme-domain: ${DOMAIN}"
    echo "    acme-email: ${ACME_EMAIL}"
    echo "    acme-http-port: ${ACME_HTTP_PORT}"
    if [[ -n "${MAX_SESSIONS}" && "${MAX_SESSIONS}" != "0" ]]; then
      echo "  max-sessions: ${MAX_SESSIONS}"
    fi
    if [[ -n "${PRESERVED_CLIENTS}" ]]; then
      printf '%s\n' "${PRESERVED_CLIENTS}"
    fi
    if [[ -n "${PRESERVED_SERVICES}" ]]; then
      printf '%s\n' "${PRESERVED_SERVICES}"
    fi
  } > "$WORK/config.yml"
}

# 7 - configuration.yml
step_config() {
  local existing="" token="" out
  if remote_as_user "[ -f '$CFG' ]" >/dev/null 2>&1; then
    existing="$(remote_as_user "cat '$CFG'")" || die "cannot read $CFG"
    token="$(printf '%s\n' "$existing" | grep -E '^[[:space:]]*join-path:' | head -n1 | awk '{print $2}' | tr -d '"')"
    PRESERVED_CLIENTS="$(printf '%s\n' "$existing" | extract_top_block clients)"
    PRESERVED_SERVICES="$(printf '%s\n' "$existing" | extract_top_block services)"
  fi

  if [[ -z "$token" ]]; then
    if [[ -z "$existing" ]]; then
      plan "generate the starter configuration (mints the 16-char join token):
      umbralink server init -config $CFG -listen $LISTEN_ADDR" || return
      out="$(remote_sudo "cd '$STATE_DIR' && sudo -u $TARGET_USER '$BIN_REMOTE' server init -config '$CFG' -listen '$LISTEN_ADDR'")" \
        || die "umbralink server init failed"
      token="$(printf '%s\n' "$out" | grep -oE '/umbralink/[a-hjkmnp-tv-z2-9]{16,24}' | head -n1 | sed 's|.*umbralink/||')"
      [[ -n "$token" ]] || die "could not parse the join token from 'server init' output"
      ok "join token: $token"
      # server init also generated and printed the web UI password once;
      # capture it before the output is discarded.
      init_pw="$(printf '%s\n' "$out" | grep -oE '^[[:space:]]+[A-Za-z0-9]{64}$' | head -n1 | tr -d '[:space:]')"
      if [[ -n "$init_pw" ]]; then
        save_webui_password "$init_pw"
        WEBUI_PASSWORD_FROM_INIT=1
      fi
    else
      # A pre-existing configuration without a join-path (pre-token config):
      # mint a token locally from the same alphabet as config.NewJoinToken
      # (16 chars, matches the config's joinTokenRe) instead of running
      # 'server init', which would refuse to touch the existing file.
      token="$(head -c 1024 /dev/urandom | tr -dc 'abcdefghjkmnpqrstvwxz23456789' | head -c 16)"
      [[ -n "$token" ]] || die "could not generate a join token"
      warn "existing configuration has no join-path - a new join token will be added: $token"
    fi
  fi

  render_config "$token"

  if [[ -z "$existing" ]]; then
    plan "write $CFG" || return
    write_remote_file "$CFG" "$WORK/config.yml" 0600 || die "writing $CFG failed"
    done_change "wrote $CFG"
  else
    if diff -q <(printf '%s\n' "$existing") "$WORK/config.yml" >/dev/null 2>&1; then
      ok "configuration already matches .env"
      return
    fi
    info "proposed configuration changes:"
    diff -u <(printf '%s\n' "$existing") "$WORK/config.yml" | sed 's/^/    /' || true
    plan "update $CFG (join-path + clients:/services: preserved)" || return
    write_remote_file "$CFG" "$WORK/config.yml" 0600 || die "writing $CFG failed"
    done_change "updated $CFG"
    if remote_as_user "[ -f '$UNIT_FILE' ]" >/dev/null 2>&1 \
      && [[ "$(remote_exec "systemctl is-active user@$UM_UID.service 2>/dev/null" || true)" == "active" ]] \
      && remote_sudo "sudo -u $TARGET_USER XDG_RUNTIME_DIR=/run/user/$UM_UID systemctl --user is-active --quiet umbralink.service" >/dev/null 2>&1; then
      remote_sudo "sudo -u $TARGET_USER XDG_RUNTIME_DIR=/run/user/$UM_UID systemctl --user restart umbralink.service" \
        || warn "restart after config change failed (listen/TLS changes need a restart)"
      ok "restarted the umbralink service (hot reload covers most fields; restart is needed for listen/TLS changes)"
    fi
  fi
}

save_webui_password() {
  local pw=$1
  mkdir -p "$SECRETS_DIR"
  chmod 700 "$SECRETS_DIR"
  printf '%s %s %s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$DOMAIN" "$pw" >> "$SECRETS_DIR/webui-password.txt"
  chmod 600 "$SECRETS_DIR/webui-password.txt"
  printf '%s\n' "${C_BOLD}Web UI password (shown once - store it safely):${C_RST}"
  printf '%s\n' "  $pw"
  ok "also saved to ${SECRETS_DIR}/webui-password.txt"
}

# 8 - web UI secret
step_webui_secret() {
  local out="" pw=""
  local secret_file="$STATE_DIR/server-webui-secret.txt"

  if remote_as_user "[ -s '$secret_file' ]" >/dev/null 2>&1; then
    if [[ "${WEBUI_PASSWORD_FROM_INIT:-0}" == 1 ]]; then
      ok "web UI secret generated by server init (password saved in ${SECRETS_DIR}/webui-password.txt)"
      return
    fi
    if [[ $ASSUME_YES == 1 ]]; then ok "web UI secret already exists"; return; fi
    local reg
    read -r -p "Web UI secret already exists. Regenerate the password? [y/N] " reg || reg="n"
    if ! [[ "$reg" =~ ^[yY]$ ]]; then ok "web UI secret left as-is"; return; fi
    out="$(remote_sudo "cd '$STATE_DIR' && printf 'y\n' | sudo -u $TARGET_USER '$BIN_REMOTE' server webui-secret")" \
      || die "webui-secret regeneration failed"
  else
    plan "generate the web UI password (shown once) and store its SHA-256 hash at $secret_file" || return
    out="$(remote_sudo "cd '$STATE_DIR' && sudo -u $TARGET_USER '$BIN_REMOTE' server webui-secret")" \
      || die "webui-secret generation failed"
  fi

  pw="$(printf '%s\n' "$out" | grep -oE '^[[:space:]]+[A-Za-z0-9]{64}$' | head -n1 | tr -d '[:space:]')"
  if [[ -z "$pw" ]]; then
    warn "could not parse the generated password from the output:"
    printf '%s\n' "$out" | sed 's/^/    /'
    return
  fi

  save_webui_password "$pw"
  done_change "web UI secret in place"
}

# 9 - systemd user unit
render_unit() {
  cat > "$WORK/umbralink.service" <<'EOF'
[Unit]
Description=umbralink homeserver (WebTransport/HTTP3 over QUIC + Let's Encrypt)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# %h = the service user's home directory; StateDirectory=umbralink resolves
# to /home/<user>/.local/state/umbralink (created with correct ownership).
WorkingDirectory=%h/.local/state/umbralink
StateDirectory=umbralink
ExecStart=%h/.local/bin/umbralink server \
  -config %h/.local/state/umbralink/configuration.yml \
  -webui WEBUI_PLACEHOLDER
Restart=on-failure
RestartSec=5
# --- logging: append to a file instead of the user journal -----------------
# User-unit logs normally go to that user's journal, which is only readable
# by members of `adm`/`systemd-journal`. Appending to a file keeps the
# service's whole lifecycle inspectable:  sudo tail -f <state dir>/umbralink.log
StandardOutput=append:%h/.local/state/umbralink/umbralink.log
StandardError=inherit
UMask=0077

# --- port 80 (Let's Encrypt HTTP-01) without running as root -------------
# CAP_NET_BIND_SERVICE lets an unprivileged process bind ports < 1024.
# NOTE: the capability path is not usable on every box - a systemd user
# manager without the capability cannot raise it into the service's ambient
# set (systemd refuses the unit with exit status 218/CAPABILITIES). The
# reliable mechanism is net.ipv4.ip_unprivileged_port_start=<acme port>,
# which step 10 applies. Do not re-add PrivateTmp: on at least one kernel
# (6.18.60+rpt-rpi-v8 + systemd 257) it made the ACME challenge listener's
# :80 bind fail with EACCES while a plain-shell bind succeeded.
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE

# --- hardening (recommended) ---------------------------------------------
NoNewPrivileges=yes
ProtectSystem=full
ProtectHome=read-only
ReadWritePaths=%h/.local/state/umbralink

[Install]
WantedBy=default.target
EOF
  sed "s|WEBUI_PLACEHOLDER|${WEBUI_LISTEN}|" "$WORK/umbralink.service" > "$WORK/umbralink.service.tmp"
  mv "$WORK/umbralink.service.tmp" "$WORK/umbralink.service"
}

enable_unit() {
  remote_sudo "sudo -u $TARGET_USER XDG_RUNTIME_DIR=/run/user/$UM_UID bash -c 'systemctl --user daemon-reload && systemctl --user enable umbralink.service && (systemctl --user is-active --quiet umbralink.service && systemctl --user restart umbralink.service || systemctl --user start umbralink.service)'" \
    || die "systemctl enable/start failed"
}

step_unit() {
  local remote_unit=""
  remote_unit="$(remote_as_user "cat '$UNIT_FILE' 2>/dev/null" || true)"
  render_unit

  if [[ -z "$remote_unit" ]]; then
    plan "install the systemd user unit at $UNIT_FILE" || return
    write_remote_file "$UNIT_FILE" "$WORK/umbralink.service" 0644 || die "writing the unit file failed"
    done_change "installed $UNIT_FILE"
    plan "daemon-reload, enable and start the umbralink user service" || return
    enable_unit
    done_change "umbralink user service enabled and started"
  else
    if diff -q <(printf '%s\n' "$remote_unit") "$WORK/umbralink.service" >/dev/null 2>&1; then
      ok "unit file already matches"
      # make sure it is enabled + running anyway
      if ! remote_sudo "sudo -u $TARGET_USER XDG_RUNTIME_DIR=/run/user/$UM_UID systemctl --user is-active --quiet umbralink.service" >/dev/null 2>&1; then
        plan "start the umbralink user service" || return
        enable_unit
        done_change "umbralink user service started"
      else
        ok "umbralink user service is running"
      fi
      return
    fi
    info "proposed unit file changes:"
    diff -u <(printf '%s\n' "$remote_unit") "$WORK/umbralink.service" | sed 's/^/    /' || true
    plan "update $UNIT_FILE, then daemon-reload + restart the service" || return
    write_remote_file "$UNIT_FILE" "$WORK/umbralink.service" 0644 || die "writing the unit file failed"
    enable_unit
    done_change "updated the unit and restarted the service"
  fi
}

# 10 - ACME port < 1024 without root (sysctl)
#
# The unit's CAP_NET_BIND_SERVICE is the first choice, but it is not usable
# on every box (see the unit's NOTE; systemd user managers only grant what
# is in their own permitted set). When the ACME HTTP-01 port is below 1024
# the installer therefore also applies the sysctl fallback, so issuance and
# renewal work either way. Trade-off: any local user on the box can then
# bind that port - accepted on a single-purpose homeserver, and it keeps
# working across kernel updates that break the capability path.
ACME_SYSCTL_FILE="/etc/sysctl.d/90-acme-port80.conf"
ACME_LIVE_PORT=""
ACME_PERSISTED_PORT=""

# probe_acme_port - collect the live and persisted
# net.ipv4.ip_unprivileged_port_start in ONE root (remote_sudo) call, for
# the same reason as probe_ufw: `sysctl` lives in /usr/sbin, which is not
# on the SSH user's PATH, so a remote_exec probe as the SSH user fails
# (masked by `|| true`) and the step re-applies on every run even though
# the value is already set. Sets ACME_LIVE_PORT (the live kernel value)
# and ACME_PERSISTED_PORT (empty when the persisted file is missing).
# Returns 1 only when the live value cannot be read at all - a missing
# persisted file is a legitimate mismatch, not a probe failure.
probe_acme_port() {
  ACME_LIVE_PORT=""; ACME_PERSISTED_PORT=""
  local out live_section persisted_section
  out="$(remote_sudo "
echo \"@@ACME_LIVE@@\"
sysctl -n net.ipv4.ip_unprivileged_port_start 2>&1 || echo \"@@ACME_LIVE_FAILED@@\"
echo \"@@ACME_PERSISTED@@\"
grep -E '^net\.ipv4\.ip_unprivileged_port_start=' '$ACME_SYSCTL_FILE' 2>/dev/null || true
echo \"@@ACME_END@@\"
")" || return 1
  case "$out" in
    *"@@ACME_END@@"*) ;;
    *) return 1 ;;
  esac
  if grep -qF '@@ACME_LIVE_FAILED@@' <<< "$out"; then return 1; fi
  live_section="$(printf '%s\n' "$out" | awk '/^@@ACME_LIVE@@$/{inb=1; next} /^@@ACME_PERSISTED@@$/{exit} inb')"
  persisted_section="$(printf '%s\n' "$out" | awk '/^@@ACME_PERSISTED@@$/{inb=1; next} /^@@ACME_END@@$/{exit} inb')"
  ACME_LIVE_PORT="$(printf '%s\n' "$live_section" | head -n1)"
  ACME_PERSISTED_PORT="$(printf '%s\n' "$persisted_section" | awk -F= 'NF >= 2 {gsub(/["[:space:]]/, "", $2); print $2; exit}')"
  if [[ -z "$ACME_LIVE_PORT" ]]; then return 1; fi
  return 0
}

# acme_port_matches - true only when the live kernel value AND the
# persisted file both carry the desired port (a live-only value is lost
# on reboot; a file-only value is not in effect yet).
acme_port_matches() {
  [[ "$ACME_LIVE_PORT" == "$ACME_HTTP_PORT" ]] \
    && [[ "$ACME_PERSISTED_PORT" == "$ACME_HTTP_PORT" ]]
}

step_acme_port() {
  if (( 10#$ACME_HTTP_PORT >= 1024 )); then
    ok "acme-http-port ${ACME_HTTP_PORT} is unprivileged - no port-80 mechanism needed"
    return
  fi

  probe_acme_port \
    || die "cannot inspect net.ipv4.ip_unprivileged_port_start as root on $SSH_TARGET - refusing to guess whether the ACME port mechanism is already in place (check sudo / sysctl availability)"

  if acme_port_matches; then
    ok "net.ipv4.ip_unprivileged_port_start=${ACME_HTTP_PORT} is set and persisted"
    return
  fi

  [[ "$ACME_LIVE_PORT" == "$ACME_HTTP_PORT" ]] \
    || warn "net.ipv4.ip_unprivileged_port_start is ${ACME_LIVE_PORT:-<unknown>}, expected ${ACME_HTTP_PORT} (live kernel value)"
  [[ "$ACME_PERSISTED_PORT" == "$ACME_HTTP_PORT" ]] \
    || warn "$ACME_SYSCTL_FILE does not persist net.ipv4.ip_unprivileged_port_start=${ACME_HTTP_PORT} (found: ${ACME_PERSISTED_PORT:-<unset>})"

  plan "set net.ipv4.ip_unprivileged_port_start=${ACME_HTTP_PORT} (the ACME HTTP-01 listener must bind port ${ACME_HTTP_PORT} without root; the unit's CAP_NET_BIND_SERVICE is not reliable on every kernel/systemd combo) - trade-off: any local user can then bind port ${ACME_HTTP_PORT}" || return
  remote_sudo "printf '# umbralink ACME HTTP-01 binds :${ACME_HTTP_PORT} without the (unreliable) CAP_NET_BIND_SERVICE path\nnet.ipv4.ip_unprivileged_port_start=${ACME_HTTP_PORT}\n' > '$ACME_SYSCTL_FILE' && sysctl -p '$ACME_SYSCTL_FILE'" \
    || die "setting net.ipv4.ip_unprivileged_port_start failed"
  # Re-probe as root: never report success on the apply command's exit
  # status alone - the value must actually be live and persisted.
  probe_acme_port \
    || die "the sysctl was set but its state could not be re-inspected as root"
  acme_port_matches \
    || die "net.ipv4.ip_unprivileged_port_start did not take effect (live: ${ACME_LIVE_PORT:-<unknown>}, persisted: ${ACME_PERSISTED_PORT:-<unset>}, expected: ${ACME_HTTP_PORT})"
  done_change "net.ipv4.ip_unprivileged_port_start=${ACME_HTTP_PORT} set and persisted in $ACME_SYSCTL_FILE"
}

# 11 - ufw
#
# The state probe MUST run as root. Every `ufw` query refuses to run for a
# non-root user ("ERROR: You need to be root to run this script", on stderr,
# empty stdout), so probing via remote_exec (the SSH user) always saw an
# empty state - inactive, no rules - even on a box where all rules were
# already present and the firewall was running. The old code suppressed
# stderr and masked failures with `|| true`, turning that into a false
# "missing rules" report and a redundant (lockout-risking) re-apply.
UFW_STATUS=""
UFW_IN_POL=""
UFW_OUT_POL=""
UFW_ENABLED=""
UFW_ADDED=""
UFW_RULES=()

# probe_ufw - collect the live ufw state in ONE root (remote_sudo) call,
# sentinel-delimited so a login banner or interleaved output cannot shift
# the sections. Sets UFW_STATUS (first line of `ufw status`), UFW_IN_POL
# and UFW_OUT_POL (values from /etc/default/ufw, quotes stripped),
# UFW_ENABLED (the `ENABLED` value from /etc/ufw/ufw.conf - that is the
# file `ufw enable`/`ufw disable` actually toggles, /etc/default/ufw has
# no ENABLED line at all) and UFW_ADDED (the verbatim output of
# `ufw show added`). Returns 1 if the state could not be taken - callers
# must not treat that as "missing rules"; an unreadable state is a hard
# error, not a prompt to re-apply.
probe_ufw() {
  UFW_STATUS=""; UFW_IN_POL=""; UFW_OUT_POL=""; UFW_ENABLED=""; UFW_ADDED=""
  UFW_RULES=(
    "ufw allow ${ACME_HTTP_PORT}/tcp"
    "ufw allow ${HTTP3_PORT}/udp"
    "ufw allow ${HTTP3_PORT}/tcp"
    "ufw allow from ${LAN_CIDR} to any port 22 proto tcp"
  )
  local out status_section defaults_section
  out="$(remote_sudo '
echo "@@UFW_STATUS@@"
ufw status 2>&1 || echo "@@UFW_STATUS_FAILED@@"
echo "@@UFW_ADDED@@"
ufw show added 2>&1 || echo "@@UFW_ADDED_FAILED@@"
echo "@@UFW_DEFAULTS@@"
grep -E "^(DEFAULT_INPUT_POLICY|DEFAULT_OUTPUT_POLICY)=" /etc/default/ufw 2>/dev/null || true
grep -E "^ENABLED=" /etc/ufw/ufw.conf 2>/dev/null || true
echo "@@UFW_END@@"
')" || return 1
  case "$out" in
    *"@@UFW_END@@"*) ;;
    *) return 1 ;;
  esac
  if grep -qF '@@UFW_STATUS_FAILED@@' <<< "$out" \
    || grep -qF '@@UFW_ADDED_FAILED@@' <<< "$out"; then
    return 1
  fi
  status_section="$(printf '%s\n' "$out" | awk '/^@@UFW_STATUS@@$/{inb=1; next} /^@@UFW_ADDED@@$/{exit} inb')"
  UFW_ADDED="$(printf '%s\n' "$out" | awk '/^@@UFW_ADDED@@$/{inb=1; next} /^@@UFW_DEFAULTS@@$/{exit} inb')"
  defaults_section="$(printf '%s\n' "$out" | awk '/^@@UFW_DEFAULTS@@$/{inb=1; next} /^@@UFW_END@@$/{exit} inb')"
  UFW_STATUS="$(printf '%s\n' "$status_section" | head -n1)"
  if [[ -z "$UFW_STATUS" ]]; then return 1; fi
  UFW_IN_POL="$(printf '%s\n' "$defaults_section" | awk -F= '$1=="DEFAULT_INPUT_POLICY" {gsub(/"/,"",$2); print $2; exit}')"
  UFW_OUT_POL="$(printf '%s\n' "$defaults_section" | awk -F= '$1=="DEFAULT_OUTPUT_POLICY" {gsub(/"/,"",$2); print $2; exit}')"
  UFW_ENABLED="$(printf '%s\n' "$defaults_section" | awk -F= '$1=="ENABLED" {gsub(/"/,"",$2); print $2; exit}')"
  return 0
}

# ufw_state_matches - true only when the probed state is exactly the
# desired one: active (exact match - "Status: inactive" contains
# "active"), the deny-in / allow-out defaults persisted in
# /etc/default/ufw, ENABLED=yes in /etc/ufw/ufw.conf so the firewall
# survives a reboot (a package reinstall can drop that line while the
# unit stays enabled), and
# every desired rule present as a whole `ufw show added` line. `ufw show
# added` prints each rule in the canonical form `ufw <command>` (v4/v6
# de-duplicated), so a whole-line match is exact - a substring match
# could be satisfied by a different, longer rule.
ufw_state_matches() {
  [[ "$UFW_STATUS" == "Status: active" ]] \
    && [[ "$UFW_IN_POL" == "DROP" ]] \
    && [[ "$UFW_OUT_POL" == "ACCEPT" ]] \
    && [[ "$UFW_ENABLED" == "yes" ]] || return 1
  local r
  for r in "${UFW_RULES[@]}"; do
    grep -qxF "$r" <<< "$UFW_ADDED" || return 1
  done
  return 0
}

step_ufw() {
  ensure_coexisting_nf_rules

  probe_ufw \
    || die "cannot inspect the ufw state as root on $SSH_TARGET - refusing to guess whether the rules are already present (check sudo / ufw availability)"

  if ufw_state_matches; then
    ok "ufw rules and defaults already match (firewall active)"
    return
  fi

  [[ "$UFW_STATUS" == "Status: active" ]] || warn "ufw is not active (ufw status: ${UFW_STATUS:-<no output>})"
  [[ "$UFW_IN_POL" == "DROP" ]] || warn "DEFAULT_INPUT_POLICY is ${UFW_IN_POL:-<unset>}, expected DROP"
  [[ "$UFW_OUT_POL" == "ACCEPT" ]] || warn "DEFAULT_OUTPUT_POLICY is ${UFW_OUT_POL:-<unset>}, expected ACCEPT"
  [[ "$UFW_ENABLED" == "yes" ]] || warn "ENABLED is ${UFW_ENABLED:-<unset>}, expected yes (firewall would not survive a reboot)"
  local missing_rules=() r
  for r in "${UFW_RULES[@]}"; do
    grep -qxF "$r" <<< "$UFW_ADDED" || missing_rules+=("$r")
  done
  if [[ ${#missing_rules[@]} -gt 0 ]]; then warn "missing rules: ${missing_rules[*]}"; fi

  warn "NOTE: enabling ufw denies everything not explicitly allowed - if LAN_CIDR (${LAN_CIDR}) does not cover your current SSH connection you will be locked out."
  plan "configure ufw: deny incoming / allow outgoing; allow ${ACME_HTTP_PORT}/tcp, ${HTTP3_PORT}/udp, ${HTTP3_PORT}/tcp; SSH only from ${LAN_CIDR}; enable the firewall" || return
  remote_sudo "ufw default deny incoming && ufw default allow outgoing && ufw allow ${ACME_HTTP_PORT}/tcp && ufw allow ${HTTP3_PORT}/udp && ufw allow ${HTTP3_PORT}/tcp && ufw allow from ${LAN_CIDR} to any port 22 proto tcp && ufw --force enable" \
    || die "ufw configuration failed"
  # Re-probe as root: never report success on the apply command's exit
  # status alone - the firewall must actually be in the desired state.
  probe_ufw \
    || die "ufw was configured but its state could not be re-inspected as root"
  ufw_state_matches \
    || die "ufw configuration did not take effect (status: ${UFW_STATUS:-<unknown>}, input: ${UFW_IN_POL:-<unset>}, output: ${UFW_OUT_POL:-<unset>}, ENABLED: ${UFW_ENABLED:-<unset>})"
  done_change "ufw configured and enabled"
}

# A second (nftables) firewall on the box ----------------------------------
#
# Some homeservers run an unrelated nftables ruleset with its own input
# lockdown (policy drop) - seen in the wild: the "pi-switch" deye-bot
# deployment's /etc/nftables/dstb.nft, re-applied from /etc/nftables.conf
# (which starts with `flush ruleset`). It drops WAN packets at the same
# netfilter priority as ufw, before the ufw tables see them: ufw shows
# "Status: active" while the box stays unreachable from the internet and
# Let's Encrypt reports "Timeout during connect (likely firewall problem)".
# If such a ruleset exists, the umbralink ports must be allowed in it too -
# in the file (survives reboot and ruleset reloads) and in the live kernel
# (works immediately).
ensure_coexisting_nf_rules() {
  local file r
  local rules=("tcp dport ${ACME_HTTP_PORT} accept" "tcp dport ${HTTP3_PORT} accept" "udp dport ${HTTP3_PORT} accept")
  for file in /etc/nftables/dstb.nft /etc/nftables/*.nft; do
    remote_exec "[ -f '$file' ]" || continue
    remote_exec "grep -q 'dstb_base' '$file'" || continue

    local file_missing=""
    for r in "${rules[@]}"; do
      remote_exec "grep -qF \"$r\" '$file'" || file_missing="$file_missing $r"
    done
    if [[ -z "$file_missing" ]]; then
      ok "coexisting nftables ruleset $file already allows the umbralink ports"
      return 0
    fi

    plan "allow the umbralink ports (${ACME_HTTP_PORT}/tcp, ${HTTP3_PORT}/tcp+udp) in the coexisting nftables input lockdown $file - a second firewall (policy drop) on this box would otherwise keep Let's Encrypt and all umbralink clients out" || return

    # Live kernel first (immediate effect, idempotent), then the ruleset
    # file (validated with an nft dry run before it replaces anything,
    # backup kept in /root):
    remote_sudo "
      if nft list chain ip dstb_base input 2>/dev/null | grep -qF 'udp dport ${HTTP3_PORT} accept'; then :; else
        nft insert rule ip dstb_base input tcp dport ${ACME_HTTP_PORT} accept
        nft insert rule ip dstb_base input tcp dport ${HTTP3_PORT} accept
        nft insert rule ip dstb_base input udp dport ${HTTP3_PORT} accept
      fi
      if nft list chain ip6 dstb_base6 input 2>/dev/null | grep -qF 'udp dport ${HTTP3_PORT} accept'; then :; else
        nft insert rule ip6 dstb_base6 input tcp dport ${ACME_HTTP_PORT} accept
        nft insert rule ip6 dstb_base6 input tcp dport ${HTTP3_PORT} accept
        nft insert rule ip6 dstb_base6 input udp dport ${HTTP3_PORT} accept
      fi
      set -e
      cp -a '$file' /root/\$(basename '$file').bak-\$(date +%Y%m%d%H%M%S)
      awk -v rules=\"tcp dport ${ACME_HTTP_PORT} accept|tcp dport ${HTTP3_PORT} accept|udp dport ${HTTP3_PORT} accept\" '
        /log prefix \"dstb-base6?-in-drop: \"/ { n = split(rules, a, \"|\"); for (i = 1; i <= n; i++) print \"        \" a[i] }
        { print }
      ' '$file' > /root/.umbralink.nft.new
      { printf \"flush ruleset\n\"; cat /root/.umbralink.nft.new; } > /root/.umbralink.nft.check
      if nft -c -f /root/.umbralink.nft.check 2>/root/.umbralink.nft.check.log; then
        chmod 0644 /root/.umbralink.nft.new
        mv /root/.umbralink.nft.new '$file'
        rm -f /root/.umbralink.nft.check /root/.umbralink.nft.check.log
        echo \"ruleset file updated (backup kept in /root)\"
      else
        rm -f /root/.umbralink.nft.new /root/.umbralink.nft.check /root/.umbralink.nft.check.log
        echo \"WARNING: nft dry run failed - the live rules are in, but $file was NOT updated; add the umbralink rules by hand. Dry-run output:\"
        sed -n '1,40p' /root/.umbralink.nft.check.log 2>/dev/null || true
      fi
    " || die "updating the coexisting nftables ruleset $file failed"
    done_change "umbralink ports allowed in $file (live ruleset + file)"
    return 0
  done
  return 0
}

# 12 - verification + summary
step_verify() {
  if [[ $NO_VERIFY == 1 ]]; then info "verification skipped (--no-verify)"; return; fi

  local svc token logtail
  svc="$(remote_exec "systemctl is-active user@$UM_UID.service 2>/dev/null" || true)"
  info "user manager: ${svc:-unknown}"

  local status_out
  status_out="$(remote_sudo "sudo -u $TARGET_USER XDG_RUNTIME_DIR=/run/user/$UM_UID systemctl --user status umbralink.service --no-pager -l --lines=10 2>&1" || true)"
  info "umbralink service status:"
  printf '%s\n' "${status_out:-    (no output - service not installed/running yet?)}" | sed 's/^/    /'

  local udp tcp
  udp="$(remote_exec "ss -ulpn 2>/dev/null | grep -E '[:.]${HTTP3_PORT}\\b' | head -n2" || true)"
  tcp="$(remote_exec "ss -tlnp 2>/dev/null | grep -E '[:.]7243\\b' | head -n2" || true)"
  if [[ -n "$udp" ]]; then ok "QUIC endpoint bound on ${HTTP3_PORT}/udp"
  else warn "nothing listening on ${HTTP3_PORT}/udp - the endpoint comes up only after the Let's Encrypt certificate is issued"; fi
  if [[ -n "$tcp" ]]; then ok "web UI bound on 7243 (tcp)"
  else warn "nothing listening on 7243/tcp - is the service running? (web UI comes up before the certificate)"; fi

  logtail="$(remote_as_user "tail -n 40 '$STATE_DIR/umbralink.log' 2>/dev/null | grep -Ei 'let.s encrypt|acme|certificate' | tail -n 4" || true)"
  if [[ -n "$logtail" ]]; then
    info "recent certificate-related log lines:"
    printf '%s\n' "$logtail" | sed 's/^/    /'
  fi

  token="$(remote_as_user "grep -E '^[[:space:]]*join-path:' '$CFG' 2>/dev/null | head -n1 | awk '{print \$2}' | tr -d '\"'" || true)"

  printf '\n%s\n' "${C_BOLD}━━ Setup complete${C_RST}"
  printf '%s\n' "  umbralink endpoint:  https://${DOMAIN}:${HTTP3_PORT}"
  printf '%s\n' "  join endpoint:       https://${DOMAIN}/umbralink/${token:-<token>}"
  printf '%s\n' "  web UI (from LAN):   ssh -L 7243:127.0.0.1:7243 ${SSH_TARGET}   →   http://127.0.0.1:7243"
  printf '%s\n' "  logs (on the box):   sudo tail -f ${STATE_DIR}/umbralink.log"
  if [[ -f "$SECRETS_DIR/webui-password.txt" ]]; then
    printf '%s\n' "  web UI password:     see ${SECRETS_DIR}/webui-password.txt (and the output above, if generated this run)"
  fi
}

# --- main ------------------------------------------------------------------------

printf '%s\n' "${C_BOLD}umbralink homeserver setup${C_RST}"
printf '%s\n' "  target:  ${SSH_TARGET}:${SSH_PORT}   (user: ${TARGET_USER})"
printf '%s\n' "  domain:  ${DOMAIN}   (http3: ${HTTP3_PORT}/udp, acme http: ${ACME_HTTP_PORT})"
printf '%s\n' "  config:  ${ENV_FILE}"
printf '\n'

build_binary
connect

step 1  "system packages"         step_packages
step 2  "system D-Bus"            step_dbus
step 3  "systemd-logind"          step_logind
step 4  "service user"            step_user
step 5  "lingering + user mgr"    step_usermanager
step 6  "umbralink binary"        step_binary
step 7  "configuration.yml"       step_config
step 8  "web UI secret"           step_webui_secret
step 9  "systemd user unit"       step_unit
step 10 "ACME port < 1024"        step_acme_port
step 11 "ufw firewall"            step_ufw
step 12 "verify + summary"        step_verify

printf '\n'
ok "done - ${CHANGED} change(s) applied, ${SKIPPED} skipped"
