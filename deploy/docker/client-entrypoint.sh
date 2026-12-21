#!/bin/sh
# umbralink client role (UMBRALINK_ROLE=client).
#
# Reached from entrypoint.sh, which has already dropped privileges to
# UMBRALINK_UID:GID and chowned the data directory. A client container is an
# OUTBOUND-ONLY peer: it dials the server over QUIC/UDP and publishes NO ports.
# At once it (a) reaches services exposed by the server / other clients, and
# (b) exposes its own local services to them via -service (relayed to
# 127.0.0.1:<port> in THIS container's network namespace — see DOCKER.md,
# "Client", for how to make the tunneled process reachable there).
#
# What this script does:
#   1. seeds the client identity (keygen) on first boot and prints the public
#      key + key ID so the admin can pre-register the client or approve its
#      join request; an identity already present at $DATA/identity.json (e.g.
#      mounted) is reused instead,
#   2. runs "umbralink client -headless" as a supervised child, restarting it
#      when the session drops (auto-reconnect).
#
# Required environment:
#   UMBRALINK_SERVER_HOST   server name or IP (e.g. vpn.example.com)
#   UMBRALINK_PASSWORD      passphrase for the identity key. Read from the
#                           environment only — never stored on disk, never put
#                           on the command line (the binary resolves it itself).
# Optional:
#   UMBRALINK_CLIENT_NAME   client name (required only to create a fresh identity)
#   UMBRALINK_SERVER_PORT   server port (default 8443; use 443 for the domain)
#   UMBRALINK_PATH          WebTransport path. Default /umbralink for a
#                           registered client; /umbralink/<join-token> to join.
#   UMBRALINK_SERVICES      services to expose, comma-separated, e.g. "web:9001/tcp,80/tcp"
#   UMBRALINK_SERVICE_ADDR  address this client's own services are reached locally
#                           at (IP or hostname; default 127.0.0.1). Set it to reach
#                           a service in a sibling container (its name) or on the
#                           Docker host (host.docker.internal / gateway IP) instead
#                           of sharing a network namespace or using host networking.
#   UMBRALINK_PIN           base64 SHA-256 leaf cert pin (optional)
#   UMBRALINK_CA            path to a PEM CA file to verify the server against
#   UMBRALINK_INSECURE      "1" to skip certificate verification (development only)
#   UMBRALINK_SERVER_NAME   TLS SNI override (e.g. when dialling by IP)
#   UMBRALINK_EXIT_AFTER    pass through to the client (e.g. 30s)
set -u

DATA="${UMBRALINK_DATA_DIR:-/data}"
ID="$DATA/identity.json"

HOST="${UMBRALINK_SERVER_HOST:-}"
PORT="${UMBRALINK_SERVER_PORT:-8443}"
WTPATH="${UMBRALINK_PATH:-}"
NAME="${UMBRALINK_CLIENT_NAME:-}"
SERVICES="${UMBRALINK_SERVICES:-}"
SVCADDR="${UMBRALINK_SERVICE_ADDR:-}"
PIN="${UMBRALINK_PIN:-}"
CA="${UMBRALINK_CA:-}"
INSECURE="${UMBRALINK_INSECURE:-}"
SERVER_NAME="${UMBRALINK_SERVER_NAME:-}"
EXIT_AFTER="${UMBRALINK_EXIT_AFTER:-}"

log() { printf '[entrypoint] %s\n' "$*" >&2; }

# --- validation ----------------------------------------------------------------
[ -n "$HOST" ] || { log "ERROR: UMBRALINK_SERVER_HOST is required (server name or IP)"; exit 2; }
[ -n "${UMBRALINK_PASSWORD:-}" ] || { log "ERROR: UMBRALINK_PASSWORD is required (passphrase for the identity key)"; exit 2; }

# --- first-boot identity seed ----------------------------------------------------
# Create the identity once, unless one is already present (mounted or left from
# a previous boot). keygen reads the passphrase from UMBRALINK_PASSWORD, so the
# secret never appears on the command line or in process listings.
if [ ! -f "$ID" ]; then
  [ -n "$NAME" ] || { log "ERROR: UMBRALINK_CLIENT_NAME is required to create a fresh identity (or mount an existing identity.json into ${ID})"; exit 2; }
  log "generating client identity for ${NAME} -> ${ID}"
  out="$(umbralink keygen -name "$NAME" -out "$ID" 2>&1)"
  status=$?
  if [ "$status" -ne 0 ]; then
    log "ERROR: keygen failed:"
    printf '%s\n' "$out" >&2
    exit 1
  fi
  printf '%s\n' "$out" >&2
  log "admit this client on the server (pre-register it, or approve its join request in the web UI):"
  printf '%s\n' "$out" | grep -E 'Public key:|Key ID:' | sed 's/^/[entrypoint]   /' >&2
fi

# --- build the client arguments --------------------------------------------------
# Use positional parameters so every env value is passed as exactly one
# argument: no word splitting, quoting or pathname expansion of untrusted
# environment values.
set -- -headless -host "$HOST" -port "$PORT" -identity "$ID"
[ -n "$WTPATH" ] && set -- "$@" -path "$WTPATH"
[ -n "$PIN" ] && set -- "$@" -pin "$PIN"
[ -n "$CA" ] && set -- "$@" -ca "$CA"
[ "$INSECURE" = "1" ] && set -- "$@" -insecure
[ -n "$SERVER_NAME" ] && set -- "$@" -server-name "$SERVER_NAME"
[ -n "$EXIT_AFTER" ] && set -- "$@" -exit-after "$EXIT_AFTER"
[ -n "$SVCADDR" ] && set -- "$@" -service-addr "$SVCADDR"
if [ -n "$SERVICES" ]; then
  oldIFS=$IFS
  IFS=,
  set -f
  for s in $SERVICES; do
    [ -n "$s" ] && set -- "$@" -service "$s"
  done
  set +f
  IFS=$oldIFS
fi

# --- signal handling -------------------------------------------------------------
STOP=0
CHILD=""
on_signal() {
  STOP=1
  [ -n "$CHILD" ] && kill "$CHILD" 2>/dev/null
}
trap on_signal TERM INT

# --- run the client (supervised, auto-reconnect) ----------------------------------
# The headless client exits when its session closes (it does not reconnect by
# itself), so we relaunch it. The child inherits our stdout/stderr, so its
# status/topology/error lines stream straight into "docker logs". A clean exit
# (status 0, e.g. -exit-after elapsed) stops the supervisor; any other exit is
# treated as a dropped session and retried. While the client is awaiting admin
# approval it simply retries with the same identity, which only refreshes the
# existing join request (the same fingerprint does not consume the server's
# per-IP new-key budget).
log "starting umbralink client (host=${HOST}:${PORT}${WTPATH:+ path=${WTPATH}}, identity=${ID}${SERVICES:+, services=${SERVICES}}${SVCADDR:+, service-addr=${SVCADDR}})"
while :; do
  [ "$STOP" -eq 1 ] && exit 0
  umbralink client "$@" &
  CHILD=$!
  wait "$CHILD" 2>/dev/null
  status=$?
  CHILD=""
  [ "$STOP" -eq 1 ] && exit 0
  if [ "$status" -eq 0 ]; then
    log "client exited cleanly - stopping"
    exit 0
  fi
  log "client exited with status ${status} - reconnecting in 2s"
  [ "$STOP" -eq 1 ] && exit 0
  sleep 2
done
