#!/bin/sh
# umbralink server role (UMBRALINK_ROLE=server, the default).
#
# Reached from entrypoint.sh, which has already dropped privileges to
# UMBRALINK_UID:GID and chowned the data directory - this script runs
# unprivileged and owns everything the server reads or writes under /data:
#   /data/configuration.yml        server config (live-reloaded when valid)
#   /data/join-requests.json       pending join requests (server-managed)
#   /data/server-webui-secret.txt  web UI password, stored as SHA-256 hex
#   /data/certmagic/               in-process ACME state (cert + key + account)
#
# What this script does:
#   1. seeds the config + web UI password on first boot,
#   2. runs the server as a supervised child and restarts it on failure.
#
# The Let's Encrypt certificate is obtained and renewed in-process by the
# server (ACME, HTTP-01 on container port 8081, which compose maps to host
# 80), so there is no sidecar: if issuance fails at startup (no internet,
# domain not resolving to this host yet, 80/tcp not forwarded) the server
# refuses to start and retries every 30s.
set -u
umask 077

DATA="${UMBRALINK_DATA_DIR:-/data}"
DOMAIN="${UMBRALINK_DOMAIN:-vpn.example.com}"
WEBUI_LISTEN="${UMBRALINK_WEBUI_LISTEN:-0.0.0.0:7243}"
# The container must bind 0.0.0.0 to be reachable through the published port,
# which compose pins to host 127.0.0.1. The server refuses a non-loopback web
# UI bind unless this explicit opt-in is set; keep the publish loopback-only.
WEBUI_ALLOW_EXPOSED="${UMBRALINK_WEBUI_ALLOW_EXPOSED:-1}"

CONFIG="$DATA/configuration.yml"
SECRET="$DATA/server-webui-secret.txt"

log() { printf '[entrypoint] %s\n' "$*" >&2; }

# UMBRALINK_DOMAIN becomes part of the YAML config and a sed expression;
# accept only a strict lowercase FQDN so shell/YAML/sed metacharacters can
# never be injected.
case "$DOMAIN" in
  *[!a-z0-9.-]*|'') log "ERROR: UMBRALINK_DOMAIN must be a lowercase fully-qualified domain name"; exit 2 ;;
esac
if ! printf '%s' "$DOMAIN" | grep -Eq '^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$'; then
  log "ERROR: UMBRALINK_DOMAIN must be a fully-qualified domain name (e.g. vpn.example.com)"
  exit 2
fi

# --- signal handling ---------------------------------------------------------

STOP=0
CHILD=""
on_signal() {
  STOP=1
  [ -n "$CHILD" ] && kill "$CHILD" 2>/dev/null
}
trap on_signal TERM INT

# --- first-boot seed -----------------------------------------------------------

# Server configuration, seeded once with a fresh random join token (same
# alphabet/rules as "umbralink server init") and the domain from the
# environment (default vpn.example.com).
#
# The seed file carries a placeholder token so the file stays a valid
# configuration: it is repo-public, so it must NEVER reach the running
# server. After the seed, the rewrite is verified below and the server
# refuses to start if the public token survives.
if [ ! -f "$CONFIG" ]; then
  token="$(head -c 4096 /dev/urandom | tr -dc 'abcdefghjkmnpqrstvwxz23456789' | cut -c1-16)"
  # Never fall back to a static (repo-public) token: a missing token means a
  # broken /dev/urandom, which is a hard failure, not a degraded start.
  [ "${#token}" -ge 8 ] || { log "ERROR: could not generate a random join token"; exit 1; }
  # Both patterns are indentation-agnostic so they keep matching if the seed
  # file's layout ever changes (acme-domain lives nested under tls:).
  tmpcfg="$(mktemp "$DATA/.configuration.XXXXXX")" || { log "ERROR: cannot create temp config"; exit 1; }
  if ! sed -e "s|^\([[:space:]]*\)join-path: .*|\1join-path: ${token}|" \
      -e "s|^\([[:space:]]*\)acme-domain: .*|\1acme-domain: ${DOMAIN}|" \
      /seed/configuration.yml > "$tmpcfg"; then
    rm -f "$tmpcfg"
    log "ERROR: failed to render configuration"
    exit 1
  fi
  chmod 0600 "$tmpcfg"
  mv -f "$tmpcfg" "$CONFIG"
  # Verify the rewrite actually happened: if the seed file's layout ever
  # changes so the pattern no longer matches, the config would still carry
  # the repo-public join token (or no join-path at all) and the server would
  # run with an endpoint that everyone who can read this repository knows.
  # Fail loud, and remove the half-seeded config so a restart re-seeds it.
  if ! grep -q "join-path: ${token}" "$CONFIG"; then
    log "ERROR: join-path rewrite failed - ${CONFIG} does not contain the fresh token; refusing to start with the seed file's public token"
    rm -f "$CONFIG"
    exit 1
  fi
  if ! grep -q "acme-domain: ${DOMAIN}" "$CONFIG"; then
    log "ERROR: acme-domain rewrite failed - ${CONFIG} does not contain ${DOMAIN}"
    rm -f "$CONFIG"
    exit 1
  fi
  if grep -q "k7m3xw9q2vr5tz4a" "$CONFIG"; then
    log "ERROR: ${CONFIG} still carries the seed file's public join token; refusing to start"
    rm -f "$CONFIG"
    exit 1
  fi
  log "wrote ${CONFIG} (acme domain: ${DOMAIN}); join endpoint token is in ${CONFIG} and the authenticated web UI"
fi

# Web UI password, generated once (the server re-reads the file per request,
# so it can be changed while running). Only the SHA-256 hash is stored in the
# secret file; the plaintext is written once to webui-password.txt (0600) so
# it never ends up in container logs.
if [ ! -s "$SECRET" ]; then
  pass="$(head -c 4096 /dev/urandom | tr -dc 'abcdefghjkmnpqrstvwxzABCDEFGHJKMNPQRSTVWXYZ23456789' | cut -c1-64)"
  [ "${#pass}" -ge 32 ] || pass="$(openssl rand -hex 24)"
  tmpsec="$(mktemp "$DATA/.webui-secret.XXXXXX")" || { log "ERROR: cannot create temp secret"; exit 1; }
  printf '%s' "$pass" | sha256sum | cut -d' ' -f1 > "$tmpsec"
  chmod 0600 "$tmpsec"
  mv -f "$tmpsec" "$SECRET"
  tmpw="$(mktemp "$DATA/.webui-password.XXXXXX")" || { log "ERROR: cannot create temp password file"; exit 1; }
  printf '%s\n' "$pass" > "$tmpw"
  chmod 0600 "$tmpw"
  mv -f "$tmpw" "$DATA/webui-password.txt"
  log "generated web UI password: plaintext written once to ${DATA}/webui-password.txt (0600; read it, then delete it); SHA-256 hash stored in ${SECRET}"
fi

# --- run the server (supervised) ----------------------------------------------

# The server itself refuses to start until the ACME certificate is issued (it
# retries in-process), so the first successful start already implies a valid
# certificate; renewals are picked up in-process without a restart.
fails=0
while :; do
  [ "$STOP" -eq 1 ] && exit 0
  log "starting umbralink server (config=${CONFIG}, web UI on ${WEBUI_LISTEN})"
  if [ "$WEBUI_ALLOW_EXPOSED" = "1" ]; then
    umbralink server -config "$CONFIG" -webui "$WEBUI_LISTEN" -webui-allow-exposed &
  else
    umbralink server -config "$CONFIG" -webui "$WEBUI_LISTEN" &
  fi
  CHILD=$!
  wait "$CHILD" 2>/dev/null
  status=$?
  CHILD=""
  [ "$STOP" -eq 1 ] && exit 0
  if [ "$status" -ne 0 ]; then
    fails=$((fails + 1))
    log "umbralink exited with status ${status} (restart ${fails}/5)"
    [ "$fails" -ge 5 ] && { log "ERROR: umbralink keeps failing - giving up"; exit "$status"; }
  else
    fails=0
  fi
  [ "$STOP" -eq 1 ] && exit 0
  sleep 2
done
