# umbralink image — server AND client roles (headless, pure Go / CGO off via -tags nogui).
#
#   docker build -f deploy/docker/Dockerfile -t umbralink:local .
#   docker build -f deploy/docker/Dockerfile --build-arg VERSION=1.2.3 -t umbralink:local .
#
# The binary is the nogui build, which contains the headless server, the
# console client, and keygen. The role is selected at run time by the
# UMBRALINK_ROLE environment variable (default "server"), read by entrypoint.sh:
#   UMBRALINK_ROLE=server  -> server-entrypoint.sh   "umbralink server"
#   UMBRALINK_ROLE=client  -> client-entrypoint.sh   "umbralink client -headless"
#
# Both roles keep their mutable state under /data (mount ./data there):
#   server: /data/configuration.yml (live-reloaded when valid),
#           /data/join-requests.json, /data/server-webui-secret.txt (SHA-256
#           hex of the web UI password, printed once on first boot), and
#           /data/certmagic/ (in-process ACME state).
#   client: /data/identity.json (the composite Ed25519 + ML-DSA-65 identity, encrypted).
#
# Server: the Let's Encrypt certificate is obtained and renewed in-process
# (ACME, HTTP-01 on container port 8081, which compose maps to host 80), so
# there is no sidecar. If issuance fails at startup the server refuses to
# start and retries every 30s. Client: outbound-only (no published ports); it
# seeds the identity on first boot, then runs the client under a supervisor
# that reconnects on drop.
#
# The service never runs as root: entrypoint.sh starts as root only long
# enough to chown /data to the target user (so every file in the bind mount
# stays accessible from the host) and then re-execs itself via su-exec as
# UMBRALINK_UID:UMBRALINK_GID (default 1000:1000). Match those to your host
# user so the data files are directly accessible from the host.

ARG VERSION=dev

# Base images are pinned to exact published point-release tags AND their
# multi-arch manifest digests (resolved via the Docker Hub API on 2026-12-06:
# https://hub.docker.com/v2/repositories/library/<image>/tags/<tag>), so a
# rebuild can never silently pull a changed or compromised point release. To
# upgrade: fetch the new tag's "digest" field from that API and replace both
# the tag and the @sha256: pin below. The build stage must provide at least
# the toolchain go.mod requires (go 1.27 for crypto/mldsa): pinning an older
# minor version would make the go command auto-download a toolchain at build
# time, defeating the pin and breaking offline builds.
FROM golang:1.27.4-alpine3.24@sha256:70bd7ddea8b6cbe5d6943cde279d6b67feb10cc924fb9100d1d8757c1575b280 AS build
ARG VERSION
WORKDIR /src
# Module files first so the dependency download layer is reused on rebuilds.
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN case "${VERSION}" in *[!A-Za-z0-9._+-]*|'') echo "invalid VERSION build arg" >&2; exit 1 ;; esac \
    && CGO_ENABLED=0 GOFLAGS=-buildvcs=false \
    go build -trimpath -tags nogui \
      -ldflags "-s -w -X github.com/zeront4e/umbralink/internal/version.Version=${VERSION}" \
      -o /out/umbralink ./cmd/umbralink

FROM alpine:3.20.10@sha256:d9e853e87e55526f6b2917df91a2115c36dd7c696a35be12163d44e6e2a4b6bc
# su-exec: entrypoint.sh uses it to drop from root to UMBRALINK_UID:GID.
RUN apk add --no-cache ca-certificates openssl su-exec
COPY --from=build /out/umbralink /usr/local/bin/umbralink
# entrypoint.sh dispatches on UMBRALINK_ROLE to the role scripts.
COPY deploy/docker/entrypoint.sh /usr/local/bin/entrypoint.sh
COPY deploy/docker/server-entrypoint.sh /usr/local/bin/server-entrypoint.sh
COPY deploy/docker/client-entrypoint.sh /usr/local/bin/client-entrypoint.sh
COPY deploy/docker/seed/configuration.yml /seed/configuration.yml
RUN chmod +x /usr/local/bin/entrypoint.sh /usr/local/bin/server-entrypoint.sh /usr/local/bin/client-entrypoint.sh
# WORKDIR /data: the web UI password file falls back to the working directory
# when not next to the binary.
WORKDIR /data
# These are the SERVER-role ports (the client role is outbound-only and
# publishes none): 8443/udp WebTransport/QUIC data plane; 8081/tcp ACME
# HTTP-01 challenge (unprivileged, mapped to host 80 by compose); 7243/tcp
# management web UI.
EXPOSE 8443/udp 8081/tcp 7243/tcp
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
