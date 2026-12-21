#!/bin/sh
# umbralink container entrypoint — thin role dispatcher.
#
# One image, two roles, selected by UMBRALINK_ROLE (default "server"):
#   server  (default)  -> server-entrypoint.sh   the umbralink server: first-boot
#                          seed of configuration.yml + web-UI password, then a
#                          supervised "umbralink server" (in-process ACME/Let's
#                          Encrypt, management web UI).
#   client             -> client-entrypoint.sh   a umbralink client peer: first-boot
#                          seed of the identity (keygen), then a supervised,
#                          auto-reconnecting "umbralink client -headless".
#
# Both roles share the same binary (the nogui build already includes server +
# client + keygen) and the same /data volume convention. This dispatcher does
# the one thing both roles need in common — drop from root to
# UMBRALINK_UID:GID so the service never runs as root and every file in the
# bind-mounted data directory stays host-accessible — then re-execs itself
# unprivileged and hands off to the role script. The role scripts do their own
# seeding and supervision; see them for details.
set -u

DATA="${UMBRALINK_DATA_DIR:-/data}"
RUN_UID="${UMBRALINK_UID:-1000}"
RUN_GID="${UMBRALINK_GID:-1000}"

log() { printf '[entrypoint] %s\n' "$*" >&2; }

# --- privilege drop -----------------------------------------------------------
# The container starts as root only long enough to chown the bind-mounted data
# directory to the target user (so every file the service writes is directly
# accessible from the host) and to re-exec this dispatcher unprivileged. The
# role scripts then run as UMBRALINK_UID:GID. Set UMBRALINK_UID/UMBRALINK_GID
# to your host user (default 1000:1000).
if [ "$(id -u)" = "0" ] && [ "$RUN_UID" != "0" ]; then
  chown -R "$RUN_UID:$RUN_GID" "$DATA" || { log "ERROR: cannot chown ${DATA} to ${RUN_UID}:${RUN_GID}"; exit 1; }
  log "dropping privileges: running as uid=${RUN_UID} gid=${RUN_GID} (data dir chowned)"
  exec su-exec "$RUN_UID:$RUN_GID" "$0"
fi
[ -w "$DATA" ] || { log "ERROR: ${DATA} is not writable by uid=$(id -u) - start as root (default), or chown ${DATA} to ${RUN_UID}:${RUN_GID}"; exit 1; }

# --- dispatch ------------------------------------------------------------------

case "${UMBRALINK_ROLE:-server}" in
  server) exec /usr/local/bin/server-entrypoint.sh ;;
  client) exec /usr/local/bin/client-entrypoint.sh ;;
  *) log "ERROR: unknown UMBRALINK_ROLE '${UMBRALINK_ROLE}' (want 'server' or 'client')"; exit 2 ;;
esac
