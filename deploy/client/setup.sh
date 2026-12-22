#!/usr/bin/env bash
#
# setup.sh - install the umbralink client and (optionally) run it as a
# systemd user service, entirely within the executing user's home directory.
#
# Flow:
#   1. check whether umbralink is installed (~/.local/bin/umbralink, the
#      location this script manages) and whether a newer version exists on
#      GitHub (github.com/zeront4e/umbralink, latest release),
#   2. on request: download the release's pure-Go (headless) binary for the
#      local architecture (umbralink-linux-<arch>-headless - the plain amd64
#      asset is the CGO/Fyne GUI build and needs the OpenGL/X11 runtime
#      libraries a headless client box lacks), verify its SHA-256 against the
#      release's CHECKSUMS.txt and install it to ~/.local/bin/umbralink (0755)
#      - the old binary is only replaced after the checksum verified - and
#      restart the user service if it is running (only when the binary,
#      passphrase or unit actually changed),
#   3. on request: set up a systemd *user* service (umbralink.service) that
#      runs the headless client and starts it automatically at boot (the
#      script enables lingering for that; when that needs root, it prints the
#      exact command).
#
# Autostart and the identity passphrase:
#   The client identity is stored, encrypted, in ~/.config/umbralink/
#   identity.json (the binary's default location). It is unlocked with a
#   passphrase that umbralink resolves in this order: -password flag,
#   UMBRALINK_PASSWORD environment variable, -password-stdin, then an
#   interactive terminal prompt (cmd/umbralink/keygen.go, resolvePassword).
#   At boot there is no terminal, so the environment variable is the only
#   unattended mechanism that works for a systemd service. With the user's
#   explicit consent, this script therefore stores the passphrase in
#
#       ~/.config/umbralink/service.env   (mode 0600)
#
#   which the unit loads via systemd's EnvironmentFile=. The unit file
#   contains no secret, and the env file is readable by the user (and root)
#   only. The alternatives were rejected on purpose:
#     * Environment= inside the unit - unit files are 0644 and their
#       effective visibility depends on the home directory's permissions;
#     * -password on the command line - visible in /proc/<pid>/cmdline;
#     * systemd-ask-password - prompts interactively, useless at boot;
#     * LoadCredential= (systemd >= 248) - the client only reads the
#       UMBRALINK_PASSWORD environment variable, so it would need a wrapper
#       script; less portable for no practical gain here.
#
# All of the user's umbralink data lives in ONE place - the client's default
# data directory (0700), which the script itself is installed into:
#   ~/.config/umbralink/
#     setup.sh            this script (0755, self-installed on first run)
#     identity.json       client identity (created by "umbralink keygen", 0600)
#     service.env         UMBRALINK_PASSWORD (0600)
#     trust.json, settings.json, umbralink.log   (created by the client)
# Only two files necessarily live outside it:
#   ~/.local/bin/umbralink                     binary (0755)
#   ~/.config/systemd/user/umbralink.service   unit file (0644, no secrets)
#     - a systemd *user* unit must live where the user manager looks; there
#     is no way to point it at another directory.
#
# Requirements: Linux, bash, coreutils (sha256sum, sort, timeout, awk), curl or wget, and
# for the service part a running systemd user session. No root, no Go.
#
# Usage:
#   ./deploy/client/setup.sh [options]
#     -y, --yes       answer yes to every confirmation - including storing
#                     the passphrase (the passphrase itself still needs a
#                     terminal, or the UMBRALINK_PASSWORD environment
#                     variable)
#     --no-service    skip the user service setup
#     -h, --help      show this help
#
# The service part also accepts these environment variables (same names as
# deploy/docker/client-entrypoint.sh) to skip the matching prompt:
#   UMBRALINK_SERVER_HOST  server name or IP (required for the service)
#   UMBRALINK_SERVER_PORT  server port (default 8443)
#   UMBRALINK_PATH         WebTransport path (default /umbralink; use the
#                          join endpoint /umbralink/<token> to self-join)
#   UMBRALINK_SERVICES     services to expose, e.g. "web:8080/tcp,ssh:22/tcp"
#   UMBRALINK_SERVER_NAME  TLS server name (SNI) override, e.g. when dialling by IP
#   UMBRALINK_SERVICE_ADDR  address this client's own services are reached locally at
#                           (IP or hostname; default 127.0.0.1)
#   UMBRALINK_CLIENT_NAME  client name (only to create a fresh identity)
#   UMBRALINK_PASSWORD     the identity passphrase (never printed)
#
# Server TLS verification (env vars only, as in the Docker client entrypoint):
#   UMBRALINK_PIN          base64 SHA-256 of the server leaf certificate
#                          (self-signed servers: the fingerprint printed by
#                          "umbralink server"; recommended over UMBRALINK_INSECURE)
#   UMBRALINK_CA           path to a PEM CA file to verify the server against
#   UMBRALINK_INSECURE=1   skip certificate verification (development only)
#
set -euo pipefail

# --- configuration -----------------------------------------------------------

REPO="zeront4e/umbralink"
BIN_DIR="$HOME/.local/bin"
BIN="$BIN_DIR/umbralink"
CONF_DIR="$HOME/.config/umbralink"
IDENTITY_FILE="$CONF_DIR/identity.json"
ENV_FILE="$CONF_DIR/service.env"
UNIT_DIR="$HOME/.config/systemd/user"
UNIT_FILE="$UNIT_DIR/umbralink.service"
UNIT_NAME="umbralink.service"
DEFAULT_PORT=8443

ASSUME_YES=0
NO_SERVICE=0

usage() { awk 'NR == 1 { next } /^#/ { sub(/^#[ ]?/, ""); print; next } { exit }' "$0"; }

while [[ $# -gt 0 ]]; do
  case "$1" in
    -y|--yes)      ASSUME_YES=1; shift ;;
    --no-service)  NO_SERVICE=1; shift ;;
    -h|--help)     usage; exit 0 ;;
    *) echo "unknown option: $1 (try --help)" >&2; exit 2 ;;
  esac
done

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

# ask <question> <y|n> - y/n prompt, default <y|n>; returns 0 for yes. With
# -y the question is not asked and the answer is yes.
ask() {
  local question=$1 def=$2 hint ans
  if [[ $def == "y" ]]; then hint="[Y/n]"; else hint="[y/N]"; fi
  if [[ $ASSUME_YES == 1 ]]; then
    return 0
  fi
  while :; do
    printf '%s %s' "$question" "$hint"
    if ! IFS= read -r ans; then die "no input for the prompt (stdin closed?)"; fi
    if [[ -z "$ans" ]]; then ans=$def; fi
    case "$ans" in
      [yY]*) return 0 ;;
      [nN]*) return 1 ;;
      *) warn "please answer y or n" ;;
    esac
  done
}

# --- preconditions -------------------------------------------------------------

case "$(uname -s)" in
  Linux) ;;
  *) die "this script is for Linux (detected $(uname -s))" ;;
esac

[[ -n "$HOME" && -d "$HOME" && -w "$HOME" ]] || die "no writable \$HOME"

DL=""
if command -v curl >/dev/null 2>&1; then
  DL="curl"
elif command -v wget >/dev/null 2>&1; then
  DL="wget"
else
  die "a download tool is required: install curl (or wget)"
fi

command -v sha256sum >/dev/null 2>&1 || die "sha256sum is required (coreutils) to verify the download"

GOARCH=""
case "$(uname -m)" in
  x86_64|amd64)  GOARCH="amd64" ;;
  aarch64|arm64) GOARCH="arm64" ;;
  *) die "no umbralink release binary for architecture '$(uname -m)' (only amd64 and arm64 are published)" ;;
esac

# The systemd user bus is addressed through $XDG_RUNTIME_DIR; in shells that
# do not export it (cron, some SSH setups) fall back to /run/user/<uid>.
if [[ -z "${XDG_RUNTIME_DIR:-}" && -d "/run/user/$(id -u)" ]]; then
  export XDG_RUNTIME_DIR="/run/user/$(id -u)"
fi

# The script manages all umbralink data at the DEFAULT config dir
# ($HOME/.config/umbralink) and pins the binary to it (keygen -out, the
# service's -identity), so it works identically in a login shell and in the
# systemd service (which has no XDG_CONFIG_HOME). If the user overrides the
# config dir, warn: the managed files live in the default place, not there.
if [[ -n "${XDG_CONFIG_HOME:-}" && "${XDG_CONFIG_HOME%/}" != "$HOME/.config" ]]; then
  warn "XDG_CONFIG_HOME is $XDG_CONFIG_HOME, but this script manages umbralink data at the default $CONF_DIR (and points the service at it). If you keep umbralink data under $XDG_CONFIG_HOME, move it to $CONF_DIR first."
fi

# --- helpers --------------------------------------------------------------------

# interactive - true when the prompts may be asked (a TTY on stdin and no -y).
interactive() { [[ $ASSUME_YES == 0 && -t 0 ]]; }

# download <url> <dest>
download() {
  if [[ $DL == "curl" ]]; then
    curl -fL --retry 3 --max-time 600 -o "$2" "$1"
  else
    wget -q -T 600 -O "$2" "$1"
  fi
}

# fetch_latest - set LATEST (version, no leading v), ASSET_NAME and
# RELEASE_URL.
fetch_latest() {
  local json url="https://api.github.com/repos/$REPO/releases/latest" assets
  if [[ $DL == "curl" ]]; then
    json="$(curl -fsSL --max-time 20 "$url")" || return 1
  else
    json="$(wget -q -T 20 -O - "$url")" || return 1
  fi
  LATEST="$(printf '%s' "$json" | sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n1)"
  LATEST="${LATEST#v}"
  [[ -n "$LATEST" ]] || return 1
  # The service runs the headless client, so install the guaranteed pure-Go
  # (nogui) artifact for this arch: the plain amd64 asset is the CGO/Fyne GUI
  # build, which needs the OpenGL/X11 runtime libraries a headless client box
  # does not have (it cannot even run "umbralink version" there).
  # Releases before the -headless artifact existed: fall back to the plain
  # asset - headless on arm64, the GUI build on amd64.
  ASSET_NAME=""
  # grep -o (not a line-based sed): it also works when the JSON is minified
  # onto a single line.
  assets="$(printf '%s' "$json" | grep -oE '"name"[[:space:]]*:[[:space:]]*"[^"]*"' | sed 's/^[^:]*:[[:space:]]*"\([^"]*\)"$/\1/' || true)"
  if grep -qx "umbralink-linux-$GOARCH-headless" <<<"$assets"; then
    ASSET_NAME="umbralink-linux-$GOARCH-headless"
  elif grep -qx "umbralink-linux-$GOARCH" <<<"$assets"; then
    ASSET_NAME="umbralink-linux-$GOARCH"
    # Only the plain amd64 asset is the CGO/Fyne GUI build. On arm64 the plain
    # asset *is* the headless build, so there the fallback is the normal path
    # and needs no warning.
    if [[ "$GOARCH" == "amd64" ]]; then
      warn "release $LATEST predates the dedicated headless artifact - installing the plain umbralink-linux-amd64, which is the GUI build and needs the GL/X11 runtime libraries to run"
    fi
  else
    warn "release $LATEST has no umbralink-linux-$GOARCH artifact"
    return 1
  fi
  RELEASE_URL="https://github.com/$REPO/releases/latest/download/$ASSET_NAME"
  return 0
}

# version of the managed binary (empty when absent or not runnable)
local_version() {
  local v=""
  [[ -x "$BIN" ]] || return 0
  v="$( "$BIN" version 2>/dev/null | awk '{print $2}' )" || true
  printf '%s' "${v:-}"
}

# ver_lt A B - 0 when version A is strictly older than B
ver_lt() {
  [[ "$1" != "$2" ]] && [[ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n1)" == "$1" ]]
}

# install_binary <version> - download, verify, install (see flow above)
install_binary() {
  local ver=$1 work line
  work="$(mktemp -d "${TMPDIR:-/tmp}/umbralink-setup.XXXXXX")"
  info "downloading umbralink $ver ($ASSET_NAME, via $DL) ..."
  if ! download "$RELEASE_URL" "$work/$ASSET_NAME"; then
    rm -rf "$work"
    die "download failed: $RELEASE_URL"
  fi
  download "https://github.com/$REPO/releases/latest/download/CHECKSUMS.txt" "$work/CHECKSUMS.txt" \
    || { rm -rf "$work"; die "could not download the release's CHECKSUMS.txt"; }
  info "verifying SHA-256 against the release's CHECKSUMS.txt ..."
  # Match the asset's checksum line by EXACT name: a substring match would
  # also pull in a sibling asset (umbralink-linux-amd64 vs
  # umbralink-linux-amd64-headless), and sha256sum -c would then fail on a
  # file that was never downloaded.
  line="$( cd "$work" && awk -v name="$ASSET_NAME" '$2 == name { print; exit }' CHECKSUMS.txt )"
  if [[ -z "$line" ]] || ! ( cd "$work" && printf '%s\n' "$line" | sha256sum -c - ); then
    rm -rf "$work"
    die "checksum verification failed - nothing was changed, aborting"
  fi
  ok "checksum verified"
  install -d -m 0755 "$BIN_DIR"
  # Install under a new name, then rename: the replacement is atomic, so a
  # concurrent user of the old binary is never left with a half-written one.
  install -m 0755 "$work/$ASSET_NAME" "$BIN.new.$$"
  mv -f "$BIN.new.$$" "$BIN"
  rm -rf "$work"
  ok "installed: $BIN (version $(local_version))"
}

# service_running - the umbralink user service is active right now
service_running() {
  command -v systemctl >/dev/null 2>&1 \
    && systemctl --user is-active --quiet "$UNIT_NAME" 2>/dev/null
}

# restart_service_if_changed - restart a running service only when what it
# runs on actually changed (a running tunnel is not dropped for no reason).
restart_service_if_changed() {
  if service_running && [[ $BINARY_UPDATED == 1 || $ENV_CHANGED == 1 || $UNIT_CHANGED == 1 ]]; then
    info "restarting the umbralink user service (its binary, passphrase or unit changed) ..."
    systemctl --user restart "$UNIT_NAME" || warn "restart failed - run: systemctl --user restart $UNIT_NAME"
  fi
}

check_user_systemd() {
  if ! command -v systemctl >/dev/null 2>&1; then
    warn "systemctl not found - the service part needs systemd"
    return 1
  fi
  if ! systemctl --user list-units --no-pager >/dev/null 2>&1; then
    warn "no systemd user session is reachable (\$XDG_RUNTIME_DIR=${XDG_RUNTIME_DIR:-unset})."
    warn "run this script from a normal login or SSH session."
    return 1
  fi
  return 0
}

# --- input validation ------------------------------------------------------------
#
# Every value interpolated into the unit file or an ExecStart line is
# validated here, the same way deploy/homeserver/setup.sh validates its .env
# values: a hand-edited env var must not be able to inject unit-file or
# command text. The values land UNQUOTED in the generated ExecStart= line,
# so the allow-lists below exclude every character that is special to
# systemd's unit-file language: whitespace (argument separator), # (comment),
# " ' ` (quoting), $ (environment expansion), and % (specifier expansion,
# e.g. "%h" would become the home directory). Only inert characters are
# accepted.

valid_host()     { [[ "$1" =~ ^[A-Za-z0-9._:\-]+$ ]]; }
valid_port()     { [[ "$1" =~ ^[0-9]{1,5}$ ]] && (( 10#$1 >= 1 && 10#$1 <= 65535 )); }
# valid_path - a WebTransport path ("/umbralink" or the join endpoint
# "/umbralink/<token>"). Allow-listed to the inert characters above; the
# default and join paths never need anything else.
valid_path()     { [[ -z "$1" || "$1" =~ ^/[A-Za-z0-9._/-]*$ ]]; }
valid_name()     { [[ "$1" =~ ^[a-z0-9][a-z0-9-]{0,62}$ ]]; }
# valid_services - a comma-separated list of service specs. Each comma
# becomes its own -service argument (the client's flag parser splits on
# commas too), so every token must be a full single-port spec:
# name:port/proto, with the port in range (an out-of-range port would only
# surface later as a crash-looping service).
valid_services() {
  local s port
  [[ -n "$1" ]] || return 0
  local IFS=','
  for s in $1; do
    [[ "$s" =~ ^[a-z0-9][a-z0-9-]{0,62}:([0-9]{1,5})/(tcp|udp)$ ]] || return 1
    port="${BASH_REMATCH[1]}"
    (( 10#$port >= 1 && 10#$port <= 65535 )) || return 1
  done
  return 0
}
# valid_ca - a PEM file path for -ca. Allow-listed (as above) and required to
# exist and be readable, so it cannot carry unit-file metacharacters into the
# ExecStart line.
valid_ca() {
  [[ -n "$1" && "$1" =~ ^[A-Za-z0-9._/-]+$ && -r "$1" ]]
}

# self_install - move this script itself into the data directory, so that all
# of the user's umbralink data (the script, the identity, the passphrase
# file, the settings, the log) shares one location: $CONF_DIR. Installed as
# temp+rename, which is safe even when it replaces the very file that is
# currently running (the running shell keeps its own inode).
self_install() {
  local src real dest tmp
  src="${BASH_SOURCE[0]:-}"
  [[ -n "$src" && -f "$src" ]] || return 0   # no source file (piped in) - nothing to install
  real="$(readlink -f "$src" 2>/dev/null || printf '%s' "$src")"
  dest="$CONF_DIR/setup.sh"
  [[ "$(dirname "$real")" == "$CONF_DIR" ]] && return 0   # already lives there
  install -d -m 0700 "$CONF_DIR"
  tmp="$(mktemp "$dest.XXXXXX")"
  cat -- "$real" > "$tmp"
  chmod 0755 "$tmp"
  mv -f "$tmp" "$dest"
  ok "setup script installed at $dest - re-run THAT for updates"
  info "the copy you ran ($real) is now redundant - delete it (unless it is your repository checkout)"
}

# --- 1. what is installed, what is available -------------------------------------

LATEST=""
ASSET_NAME=""
RELEASE_URL=""
UNIT_TMP=""
BINARY_UPDATED=0
ENV_CHANGED=0
UNIT_CHANGED=0

UNIT_TMP_CLEANUP() {
  if [[ -n "$UNIT_TMP" && -f "$UNIT_TMP" ]]; then rm -f "$UNIT_TMP"; fi
  # A failed install would otherwise leave a staged binary behind.
  rm -f "$BIN.new.$$"
  return 0
}
trap UNIT_TMP_CLEANUP EXIT

printf '%s\n' "${C_BOLD}umbralink client setup (everything under $HOME)${C_RST}"
printf '\n'

self_install

info "check installation"
LOCAL="$(local_version)"
if [[ -n "$LOCAL" ]]; then
  info "installed: $BIN (version $LOCAL)"
elif [[ -e "$BIN" ]]; then
  # Present but unrunnable: e.g. an older GUI (CGO/Fyne) build on a machine
  # without the OpenGL/X11 runtime libraries. It will be replaced below.
  # (|| true: the run attempt itself fails - that is the point - and the
  # failing pipeline must not trip set -e.)
  bin_err="$("$BIN" version 2>&1 | head -n1 || true)"
  warn "installed: $BIN is present but does not run: ${bin_err:-(no output)}"
  info "it will be replaced by the download below"
else
  info "installed: not found at $BIN"
fi
PATH_UM="$(command -v umbralink 2>/dev/null || true)"
if [[ -n "$PATH_UM" && "$PATH_UM" != "$BIN" ]]; then
  info "on PATH:  $PATH_UM (this script installs and manages $BIN for the service)"
fi

fetch_latest || true
if [[ -n "$LATEST" ]]; then
  info "latest GitHub release: $LATEST"
else
  warn "could not determine the latest release (offline, or no release published yet)"
fi

NEED_INSTALL=0
if [[ -z "$LOCAL" && -n "$LATEST" ]]; then
  NEED_INSTALL=1
elif [[ -n "$LOCAL" && -n "$LATEST" ]] && ver_lt "$LOCAL" "$LATEST"; then
  NEED_INSTALL=1
elif [[ -n "$LOCAL" && -n "$LATEST" ]] && ver_lt "$LATEST" "$LOCAL"; then
  info "installed $LOCAL is newer than the latest release ($LATEST) - keeping it"
fi

# --- 2. download / update ---------------------------------------------------------

if [[ $NEED_INSTALL == 1 ]]; then
  if [[ -z "$LOCAL" ]]; then
    info "umbralink is not installed. This will:"
    printf '    • download umbralink %s (%s) from the GitHub release\n' "$LATEST" "${ASSET_NAME:-umbralink-linux-$GOARCH}"
    printf '    • verify its SHA-256 against the release%s CHECKSUMS.txt\n' "'"
    printf '    • install it to %s (0755)\n' "$BIN"
    if ! ask "Download and install umbralink $LATEST?" y; then
      warn "skipping the installation"
    else
      install_binary "$LATEST"
      BINARY_UPDATED=1
    fi
  else
    info "an update is available: $LOCAL -> $LATEST. This will:"
    printf '    • download umbralink %s (%s) from the GitHub release\n' "$LATEST" "${ASSET_NAME:-umbralink-linux-$GOARCH}"
    printf '    • verify its SHA-256 against the release%s CHECKSUMS.txt\n' "'"
    printf '    • replace %s\n' "$BIN"
    printf '    • restart the umbralink user service, if it is running\n'
    if ! ask "Update umbralink from $LOCAL to $LATEST?" n; then
      warn "keeping the installed version $LOCAL"
    else
      install_binary "$LATEST"
      BINARY_UPDATED=1
    fi
  fi
fi

LOCAL="$(local_version)"
if [[ -z "$LOCAL" && -e "$BIN" ]]; then
  # Present but unrunnable right after an install.
  bin_err="$("$BIN" version 2>&1 | head -n1 || true)"
  if [[ "$GOARCH" == "amd64" ]]; then
    # Most likely the plain (non-headless) asset of a release from before the
    # -headless artifact existed: the CGO/Fyne GUI build, which needs the
    # OpenGL/X11 runtime libraries this machine does not have.
    die "the installed binary does not run: ${bin_err:-(no output)}. It is probably the GUI build, which needs the OpenGL/X11 runtime libraries - wait for a release that ships the umbralink-linux-amd64-headless asset, or install that library set (libGL, libX11, libwayland, libxkbcommon)"
  fi
  # On arm64 the plain asset is pure Go with no runtime dependencies, so a
  # binary that does not run means the download itself is suspect.
  die "the installed binary does not run: ${bin_err:-(no output)}. The umbralink-linux-$GOARCH asset is pure Go with no runtime dependencies, so the download is probably corrupt or for the wrong architecture (this machine reports $(uname -m)) - delete $BIN and re-run this script"
fi
[[ -n "$LOCAL" ]] || die "no umbralink binary at $BIN (the installation was skipped or not possible) - nothing to set up"

# --- 3. user service ----------------------------------------------------------------

manual_run_hint() {
  local line="    $BIN client -headless -host ${SERVER_HOST:-<server host>}"
  if [[ -n "${SERVER_PORT:-}" && "$SERVER_PORT" != "$DEFAULT_PORT" ]]; then
    line+=" -port $SERVER_PORT"
  fi
  [[ -n "${JOIN_PATH:-}" ]] && line+=" -path $JOIN_PATH"
  [[ -n "${UMBRALINK_SERVER_NAME:-}" ]] && line+=" -server-name $UMBRALINK_SERVER_NAME"
  [[ -n "${UMBRALINK_SERVICE_ADDR:-}" ]] && line+=" -service-addr $UMBRALINK_SERVICE_ADDR"
  info "To run the client manually (it prompts for the passphrase in the terminal):"
  printf '%s\n' "$line"
}

if [[ $NO_SERVICE == 1 ]]; then
  info "skipping the user service (--no-service)"
  manual_run_hint
  exit 0
fi

if ! ask "Set up umbralink as a systemd user service (auto-start at boot)?" y; then
  info "not setting up the service."
  manual_run_hint
  exit 0
fi

check_user_systemd || exit 1

# Inputs (env-var pre-fills skip the prompt; see the header).
SERVER_HOST="${UMBRALINK_SERVER_HOST:-}"
SERVER_PORT="${UMBRALINK_SERVER_PORT:-$DEFAULT_PORT}"
JOIN_PATH="${UMBRALINK_PATH:-}"
SERVICES="${UMBRALINK_SERVICES:-}"
CLIENT_NAME="${UMBRALINK_CLIENT_NAME:-}"

if [[ -z "$SERVER_HOST" ]]; then
  if ! interactive; then
    die "the server host is required: pass it as UMBRALINK_SERVER_HOST (or run this script interactively)"
  fi
  IFS= read -r -p "server host (name or IP): " SERVER_HOST || die "no input (stdin closed?)"
fi
valid_host "$SERVER_HOST" || die "invalid server host '$SERVER_HOST' (want a name or IP, no spaces)"

if [[ ${UMBRALINK_SERVER_PORT:-} == "" ]] && interactive; then
  IFS= read -r -p "server port [$DEFAULT_PORT]: " SERVER_PORT || SERVER_PORT=""
  [[ -n "$SERVER_PORT" ]] || SERVER_PORT="$DEFAULT_PORT"
fi
valid_port "$SERVER_PORT" || die "invalid server port '$SERVER_PORT' (want 1-65535)"

if [[ ${UMBRALINK_PATH:-} == "" ]] && interactive; then
  IFS= read -r -p "join path (empty for the default /umbralink) []: " JOIN_PATH || JOIN_PATH=""
fi
valid_path "$JOIN_PATH" || die "invalid join path '$JOIN_PATH' (must start with / and contain no spaces)"

if [[ ${UMBRALINK_SERVICES:-} == "" ]] && interactive; then
  IFS= read -r -p "services to expose (name:port/proto each, comma-separated; empty for none) []: " SERVICES \
    || SERVICES=""
fi
valid_services "$SERVICES" || die "invalid services '$SERVICES' (want name:port/proto each, e.g. web:8080/tcp,ssh:22/tcp)"

if [[ -n "${UMBRALINK_PIN:-}" ]]; then
  [[ "${UMBRALINK_PIN}" =~ ^[A-Za-z0-9+/=]{40,80}$ ]] || die "invalid UMBRALINK_PIN (want the base64 SHA-256 of the server leaf certificate)"
fi
if [[ -n "${UMBRALINK_CA:-}" ]]; then
  valid_ca "$UMBRALINK_CA" || die "UMBRALINK_CA must be a readable PEM file path using only [A-Za-z0-9._/-] (no spaces or shell/systemd metacharacters)"
fi
if [[ -n "${UMBRALINK_INSECURE:-}" && "${UMBRALINK_INSECURE}" != "1" ]]; then
  die "UMBRALINK_INSECURE must be 1 (or unset)"
fi
if [[ "${UMBRALINK_INSECURE:-}" == "1" ]]; then
  warn "UMBRALINK_INSECURE=1: the service will SKIP all certificate verification (development only - prefer UMBRALINK_PIN)"
fi
if [[ -n "${UMBRALINK_SERVER_NAME:-}" ]]; then
  valid_host "$UMBRALINK_SERVER_NAME" || die "invalid UMBRALINK_SERVER_NAME '$UMBRALINK_SERVER_NAME' (want a DNS name or IP, no spaces or metacharacters)"
fi
if [[ -n "${UMBRALINK_SERVICE_ADDR:-}" ]]; then
  valid_host "$UMBRALINK_SERVICE_ADDR" || die "invalid UMBRALINK_SERVICE_ADDR '$UMBRALINK_SERVICE_ADDR' (want an IP or hostname, no spaces or metacharacters)"
fi

# client_args - the headless client's argument list, as one space-joined
# string (every token already validated above).
client_args() {
  local out="client -headless -host $SERVER_HOST" s old
  if [[ "$SERVER_PORT" != "$DEFAULT_PORT" ]]; then out+=" -port $SERVER_PORT"; fi
  if [[ -n "$JOIN_PATH" ]]; then out+=" -path $JOIN_PATH"; fi
  if [[ -n "${UMBRALINK_PIN:-}" ]]; then out+=" -pin $UMBRALINK_PIN"; fi
  if [[ -n "${UMBRALINK_CA:-}" ]]; then out+=" -ca $UMBRALINK_CA"; fi
  if [[ "${UMBRALINK_INSECURE:-}" == "1" ]]; then out+=" -insecure"; fi
  if [[ -n "${UMBRALINK_SERVER_NAME:-}" ]]; then out+=" -server-name $UMBRALINK_SERVER_NAME"; fi
  if [[ -n "${UMBRALINK_SERVICE_ADDR:-}" ]]; then out+=" -service-addr $UMBRALINK_SERVICE_ADDR"; fi
  if [[ -n "$SERVICES" ]]; then
    old=$IFS; IFS=','
    for s in $SERVICES; do
      IFS=$old
      out+=" -service $s"
      IFS=','
    done
    IFS=$old
  fi
  printf '%s' "$out"
}

info "this will run:   $BIN $(client_args)"
info "with the unit:   $UNIT_FILE"
info "starting:        automatically at boot (lingering) and on crash / dropped session"
info "and storing:     the identity passphrase in $ENV_FILE (0600) - see below"

# --- identity ------------------------------------------------------------------------

NEW_IDENTITY=0
if [[ -f "$IDENTITY_FILE" ]]; then
  ok "identity found: $IDENTITY_FILE"
else
  NEW_IDENTITY=1
  info "no client identity yet - it will be created with 'umbralink keygen' (encrypted with the passphrase you choose)"
  if [[ -z "$CLIENT_NAME" ]]; then
    if ! interactive; then
      die "a client name is required to create a fresh identity: pass it as UMBRALINK_CLIENT_NAME"
    fi
    IFS= read -r -p "client name (e.g. laptop): " CLIENT_NAME || die "no input (stdin closed?)"
  fi
  valid_name "$CLIENT_NAME" || die "invalid client name '$CLIENT_NAME' (want lowercase, digits, '-', max 63 chars)"
fi

# consent_store_password - the mandatory gate for storing the passphrase.
# Default: NO. Only an explicit yes (or -y) passes.
consent_store_password() {
  printf '%s\n' "${C_BOLD}Autostart needs the identity passphrase stored:${C_RST}"
  printf '\n'
  printf '  The client identity (%s) is encrypted with a\n' "$IDENTITY_FILE"
  printf '  passphrase. To start umbralink at boot without a terminal, the\n'
  printf '  service must read it from a file:\n'
  printf '\n'
  printf '      file:     %s   (mode 0600)\n' "$ENV_FILE"
  printf '      content:  UMBRALINK_PASSWORD=\"<your passphrase>\"\n'
  printf '\n'
  printf '  The file is readable by you (and root) only. Anyone who can read\n'
  printf '  it can unlock the client identity. The unit file itself contains\n'
  printf '  no secret. Without this, autostart is impossible - umbralink can\n'
  printf '  only be started by hand in a terminal.\n'
  printf '\n'
  ask "Store the passphrase for automatic startup?" n
}

# verify_passphrase <pw> - prove <pw> unlocks the identity. The probe runs the
# headless client against a dead local port: identity unlocking happens before
# any network I/O, so a correct passphrase prints "connecting to
# 127.0.0.1:1" (the dial then fails after a few seconds, as expected); a wrong
# one prints "unlock identity" in under a second. The probe is capped with
# `timeout` (coreutils): the markers print before any network I/O, but the
# client's own 30 s connection context would otherwise still have to run out
# before the check can return.
verify_passphrase() {
  local out
  out="$(UMBRALINK_PASSWORD="$1" timeout 45 "$BIN" client -headless -identity "$IDENTITY_FILE" -host 127.0.0.1 -port 1 2>&1)" || true
  if grep -q 'unlock identity' <<<"$out"; then
    return 1
  fi
  if grep -q 'connecting to' <<<"$out"; then
    return 0
  fi
  warn "unexpected output from the passphrase check:"
  printf '%s\n' "$out" | sed 's/^/      /'
  return 1
}

PASSPHRASE=""

if [[ $NEW_IDENTITY == 1 ]]; then
  # A fresh identity needs the passphrase for keygen itself, whether or not
  # it ends up stored for the service.
  if [[ -n "${UMBRALINK_PASSWORD:-}" ]]; then
    info "using the passphrase from the UMBRALINK_PASSWORD environment variable"
    PASSPHRASE="$UMBRALINK_PASSWORD"
  else
    interactive || die "no passphrase source: run this script interactively, or set UMBRALINK_PASSWORD"
    local_pw=""
    while :; do
      IFS= read -r -s -p "identity passphrase: " PASSPHRASE || die "no input (stdin closed?)"
      echo
      if [[ -z "$PASSPHRASE" ]]; then warn "the passphrase must not be empty"; continue; fi
      IFS= read -r -s -p "repeat passphrase:   " local_pw || die "no input (stdin closed?)"
      echo
      if [[ "$PASSPHRASE" != "$local_pw" ]]; then warn "passphrases do not match - try again"; PASSPHRASE=""; continue; fi
      break
    done
  fi

  info "creating the client identity for '$CLIENT_NAME' ..."
  # -out pins the identity to the managed location ($CONF_DIR) instead of the
  # process's default config dir, so it is the exact file the service unit
  # points at (render_unit passes it back to the client via -identity).
  keygen_out="$(UMBRALINK_PASSWORD="$PASSPHRASE" "$BIN" keygen -name "$CLIENT_NAME" -out "$IDENTITY_FILE" 2>&1)" \
    || die "keygen failed: $keygen_out"
  ok "identity created: $IDENTITY_FILE"
  printf '%s\n' "$keygen_out" | sed 's/^/      /'
  info "register this client on the server: pre-register the public key ('umbralink server client add'), or approve the join request in the web UI using the key ID above."

  if ! verify_passphrase "$PASSPHRASE"; then
    die "unexpected: the new identity cannot be unlocked with the passphrase just created"
  fi
  ok "passphrase verified"

  if ! consent_store_password; then
    warn "not storing the passphrase - the user service (with autostart) is NOT set up."
    warn "the identity stays in place for manual use (terminal prompt)."
    manual_run_hint
    exit 0
  fi
else
  # An existing identity: ask for consent BEFORE asking for the passphrase,
  # so the secret is never requested when it would not be stored.
  if ! consent_store_password; then
    warn "not storing the passphrase - the user service (with autostart) is NOT set up."
    manual_run_hint
    exit 0
  fi
  if [[ -n "${UMBRALINK_PASSWORD:-}" ]]; then
    info "using the passphrase from the UMBRALINK_PASSWORD environment variable"
    PASSPHRASE="$UMBRALINK_PASSWORD"
    verify_passphrase "$PASSPHRASE" || die "UMBRALINK_PASSWORD does not unlock $IDENTITY_FILE"
  else
    interactive || die "no passphrase source: run this script interactively, or set UMBRALINK_PASSWORD"
    while :; do
      IFS= read -r -s -p "identity passphrase: " PASSPHRASE || die "no input (stdin closed?)"
      echo
      if [[ -z "$PASSPHRASE" ]]; then warn "the passphrase must not be empty"; continue; fi
      if verify_passphrase "$PASSPHRASE"; then
        ok "passphrase verified"
        break
      fi
      warn "that passphrase does not unlock the identity - try again"
    done
  fi
fi

# --- write the env file and the unit ----------------------------------------------------

# write_env_file <passphrase> - atomic; the value is always double-quoted with
# systemd's C-style escaping (backslashes and quotes), so any passphrase
# survives the EnvironmentFile= round trip byte-for-byte. Sets ENV_CHANGED.
# A newline is the one character that cannot be represented: the env file is
# line-oriented, so it is rejected rather than silently truncated.
write_env_file() {
  local esc content tmp
  [[ "$1" == *$'\n'* ]] && die "the passphrase must not contain a newline (the service reads it from a line-oriented env file)"
  esc="${1//\\/\\\\}"
  esc="${esc//\"/\\\"}"
  content="# umbralink identity passphrase - managed by deploy/client/setup.sh
# Read by the umbralink user service at startup (EnvironmentFile=).
# Edit this file (or re-run the script), then: systemctl --user restart $UNIT_NAME
UMBRALINK_PASSWORD=\"$esc\"
"
  if [[ -f "$ENV_FILE" ]] && [[ "$(cat "$ENV_FILE")" == "${content%$'\n'}" ]]; then
    ENV_CHANGED=0
    ok "passphrase unchanged in $ENV_FILE (0600)"
    return 0
  fi
  tmp="$(mktemp "$ENV_FILE.XXXXXX")"
  printf '%s' "$content" > "$tmp"
  chmod 0600 "$tmp"
  mv -f "$tmp" "$ENV_FILE"
  ENV_CHANGED=1
  ok "passphrase stored in $ENV_FILE (0600)"
}

write_env_file "$PASSPHRASE"

# render_unit - the unit file. Every interpolated value was validated above.
render_unit() {
  local execstart desc
  execstart="$(client_args)"
  desc="umbralink client (WebTransport tunnel to $SERVER_HOST"
  if [[ "$SERVER_PORT" != "$DEFAULT_PORT" ]]; then desc+=":$SERVER_PORT"; fi
  desc+=")"
  cat <<EOF
[Unit]
Description=$desc
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# The console client exits when its session closes (it does not reconnect by
# itself), so Restart=always is what keeps it connected: a server restart, a
# network drop or a still-pending join request all self-heal after RestartSec.
# An explicit "systemctl --user stop $UNIT_NAME" is NOT restarted.
# %h is the user's home directory (a systemd specifier), so these paths stay
# correct even when $HOME contains spaces - a unit file cannot quote them.
# Keep them in sync with $BIN / $ENV_FILE / $IDENTITY_FILE above. The client
# is told the identity location explicitly (-identity) so it reads the file
# this script manages regardless of the service's own XDG_CONFIG_HOME.
ExecStart=%h/.local/bin/umbralink $execstart -identity %h/.config/umbralink/identity.json
# UMBRALINK_PASSWORD comes from a 0600 file; the unit itself holds no secret.
EnvironmentFile=%h/.config/umbralink/service.env
Restart=always
RestartSec=5
# Files the client creates (identity, trust store, ...) stay private.
UMask=0077
NoNewPrivileges=yes

[Install]
WantedBy=default.target
EOF
}

install -d -m 0755 "$UNIT_DIR"
UNIT_TMP="$(mktemp "$UNIT_DIR/.umbralink.service.XXXXXX")"
render_unit > "$UNIT_TMP"
chmod 0644 "$UNIT_TMP"

UNIT_CHANGED=1
if [[ -f "$UNIT_FILE" ]] && diff -u "$UNIT_FILE" "$UNIT_TMP" >/dev/null; then
  UNIT_CHANGED=0
  ok "unit file unchanged"
fi
if [[ $UNIT_CHANGED == 1 && -f "$UNIT_FILE" ]]; then
  info "proposed unit file changes:"
  diff -u "$UNIT_FILE" "$UNIT_TMP" | sed 's/^/    /' || true
  if ! ask "update the unit file (and restart the service)?" y; then
    warn "leaving the existing unit file untouched - the service was not set up"
    exit 0
  fi
fi
mv -f "$UNIT_TMP" "$UNIT_FILE"
UNIT_TMP=""
ok "unit file: $UNIT_FILE"

systemctl --user daemon-reload
systemctl --user enable "$UNIT_NAME"
if service_running; then
  restart_service_if_changed
  ok "service $UNIT_NAME enabled and running"
else
  systemctl --user start "$UNIT_NAME"
  ok "service $UNIT_NAME enabled and started"
fi

# --- lingering (start at boot, not only at login) ---------------------------------------

LINGER_USER="${USER:-$(id -un)}"
if command -v loginctl >/dev/null 2>&1; then
  linger_state="$(loginctl show-user "$LINGER_USER" -p Linger 2>/dev/null || true)"
  if [[ "$linger_state" == "Linger=yes" ]]; then
    ok "lingering is enabled - the service starts at boot"
  elif loginctl enable-linger "$LINGER_USER" 2>/dev/null; then
    ok "enabled lingering for $LINGER_USER - the service starts at boot"
  else
    warn "could not enable lingering (on this system it needs root or a polkit approval)."
    warn "run it once so the service starts at BOOT (not only at login):"
    printf '    sudo loginctl enable-linger %s\n' "$LINGER_USER"
  fi
else
  warn "loginctl not found - enable lingering manually: loginctl enable-linger $LINGER_USER"
fi

# --- result -----------------------------------------------------------------------------

sleep 2
if service_running; then
  ok "the service is running"
else
  warn "the service is not (yet) running - recent log lines:"
  journalctl --user -u "$UNIT_NAME" -n 5 --no-pager 2>/dev/null | sed 's/^/    /' || true
  info "the service keeps retrying every 5s: if the log says 'awaiting admin approval' or 'public key does not match', the key still has to be registered/approved on the server; a TLS error means the pin/CA (UMBRALINK_PIN/UMBRALINK_CA) does not match the server certificate."
fi

printf '\n'
printf '%s\n' "${C_BOLD}── done ─────────────────────────────────────────────────────────${C_RST}"
printf '  everything:  %s (setup script, identity, passphrase, settings, log)\n' "$CONF_DIR"
printf '  binary:      %s (%s)\n' "$BIN" "$(local_version)"
printf '  identity:    %s\n' "$IDENTITY_FILE"
printf '  passphrase:  %s (0600, read by the service at startup)\n' "$ENV_FILE"
printf '  unit:        %s\n' "$UNIT_FILE"
printf '\n'
printf '  status:      systemctl --user status %s\n' "$UNIT_NAME"
printf '  logs:        journalctl --user -u %s -f\n' "$UNIT_NAME"
printf '  stop:        systemctl --user stop %s\n' "$UNIT_NAME"
printf '\n'
printf '  change the passphrase: edit %s (UMBRALINK_PASSWORD=...), then\n' "$ENV_FILE"
printf '      systemctl --user restart %s\n' "$UNIT_NAME"
printf '  uninstall:   systemctl --user disable --now %s\n' "$UNIT_NAME"
printf '               rm %s; rm -rf %s; rm %s   # unit / all data / binary\n' "$UNIT_FILE" "$CONF_DIR" "$BIN"
