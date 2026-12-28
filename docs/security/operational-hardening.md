# Operational hardening: limits, validation, and supply chain

Brief inventory of the defensive limits and build/deployment hardening that do
not fit neatly into the protocol-focused documents. For the mechanism steps
see the other files in this directory.

## Resource limits and DoS controls

| Area | Limit / mechanism | Source |
|---|---|---|
| QUIC connections | global cap `2 × max-sessions`, per-IP `2 × max-sessions-per-ip` (IPv6 `/64` bucket); QUIC Retry when >200 new conns/s | `internal/server/server.go`: `serveQUIC`, `quicConnContext`, `quicSourceValidator`, `tryBeginQUICConn` |
| HTTP/3 headers | `MaxHeaderBytes = 16 KiB` | `Server.Start` |
| Sessions | global default 512, per-IP default 32; 503 + `Retry-After: 5`; slot reserved before path check; held through grace teardown | `tryBeginSession`/`releaseSession`, `handleSession` |
| Pre-auth frames | `protocol.MaxAuthPayload = 64 KiB`; no full-payload allocation above cap; base64 length prechecks | `protocol.DecodeLimited`, `handshake`, `ParsePublicKey`/`ParseSignature` |
| Control stream | first stream accepted within `auth-timeout`; control writes bounded 10s | `handleSession`, `session.send` |
| Data streams | client-opened cap 256/session; destination relay cap 256; 5s header read deadline server+client; client incoming handler semaphore 256 | `acceptClientStreams`, `routeClientStream`, `acceptStreamsLoop`, `handleIncomingStream` |
| Pairing | 15s handshake timeout; 2 concurrent + 10 starts/min per client; ≤8 pairs per peer; target accept cap 2 | `internal/e2e`, `internal/server/pairing.go`, `internal/client/peer.go` |
| Logs | ring 1000 lines × 2048 bytes max; pre-auth 20 lines/s; control error logs 20/s; sanitized control chars; metrics/log injection defenses | `webui_logs.go`, `server.go`, `session.go` |
| Announces | max 64 services, 32 ports/service, description 256; shape check before icon decode; 10 announces/10s per session; fleet icon budget 64 MiB; icon dims ≤512 after normalize | `registry.go`, `session.go`, `config/icon.go` |
| Notifications | message/runes limit; request-ID validation; restriction ≤256; 10/min per sender; payload ≤ protocol max; receiver rate limit 10/min default; callback concurrency 16 | `notifications.go`, `servicenotify`, `client.go` |
| Icons/images | source ≤1.5 MiB, dims ≤8192, pixels ≤16M, format allow-list PNG/JPEG/GIF/WebP, output PNG ≤512×512/1.5 MiB; `DownscalePNG` header precheck | `config/icon.go` |
| Sounds/WAV | size/duration/format validation; 32-bit-safe chunk arithmetic | `notify/sound.go` |
| Status feed | cache 1024, snapshot 256, 100ms per-session report throttle, per-recipient access filter, only real service names | `statusfeed.go`, `registry.go` |
| Join store | cap 256, 64 new keys/min/IP (IPv6 `/64`), debounced `0600` persistence, expired prune | `join.go` |
| Service requests | cap 256 total / 64 per owner, icon budget, validated on load | `service_requests.go` |
| Trust/topology | trust entries ≤4096; topology peers unique ≤256; per-peer services ≤256, ports ≤32 | `trust.go`, `client/topology.go` |
| Datagram | QUIC datagrams only for client-to-client (E2E sealed); max payload validated by E2E; receiver window 4096 | `e2e/keys.go` |
| Idle/power | idle cutoff only closes with no active tunnels; keep-alive/backoff bounded; expired/revoked keys stop sessions | `client/activity.go`, `keeper.go`, `server.go` |

## Input and configuration validation

* Strict YAML (`KnownFields(true)`), second-document rejection. Durations range
  checked. Names `^[a-z0-9][a-z0-9-]{0,62}$`.
* Loopback/subnet validation: subnet inside `127.0.0.0/8`, at most /30, no host
  bits, not overlapping `127.0.0.0/24` or `127.0.1.0/24`; local IPs canonical
  IPv4 inside subnet, not network/broadcast. Unique IPs and unique composite
  public keys. `created-at` required. TLS/ACME fields mutually exclusive and
  cert/key paired. Access list names must exist. Listen-address specific
  unicast. Join token 16–24 chars when set.
* Dynamic announcements: names/ports/descriptions/icon budgets validated before
  storage or broadcast. Configured service ports stay authoritative.
* Notification click URLs: scheme blocklist shared with shortcuts
  (`javascript`, `data`, `file`, `vbscript`, `intent`, `ms-msdt`, `search-ms`,
  `shell`, `content`, `android-app`). Length/controls checked at config load,
  notification display and reopen.
* Icons/sounds decoded with header dimension/size guards before full decode.
* HTTP API strict JSON, 1 MiB body limit, content-type check, action registry
  validation. Web UI CSRF + Host/Origin + CSP as in
  [web-ui-and-http-api.md](web-ui-and-http-api.md).

## Dependency, build, and release hardening

* `go.mod`: Go `1.27.5`; `golang.org/x/image v0.49.0`, `x/net v0.65.0`,
  `x/crypto v0.61.0`, `x/text v0.45.0`, `x/sys v0.51.0`, `x/term v0.49.0`,
  test-only `go-jose v4.1.9`. `govulncheck ./...` reports no vulnerabilities.
  `go mod verify` passes.
* Web UI: Preact `10.29.8`, Vitest `5.1.2`, jsdom `31.3.0`, esbuild `0.28.2`.
  Committed `dist/` rebuilt from `src/`; `npm test` and `npm audit` clean.
* Docker: build stage `golang:1.27.5-alpine3.24@sha256:...`. Runtime
  `alpine:3.24@sha256:...`. No secrets copied:
  `.dockerignore` excludes `/android-signing/`, `/fdroid-repo-signing/`,
  `*.pk8`, `*.pem`, `*.b64`, `*.der` and local data/env dirs. Entrypoint drops
  privileges to `UMBRALINK_UID:GID`, writes the first-boot web UI password to a
  `0600` file, hashes without newline, and does not log the join token.
* Release workflow: pinned GitHub Actions by full SHA. `go vet` + `go test`
  blocking. Artifact upload fails if missing. Android signing keys from
  actions secrets with `set +x`, 0700/0600 temp, cleanup. APK re-signed +
  F-Droid index signed. Cosign bundles for release assets.
* Android manifest: `allowBackup="false"`, `usesCleartextTraffic="false"`
  (injected post-package by `tools/manifestpatch`; Fyne's binres table
  predates it),
  signature permission on internal exported components, read-only hash-named
  notification provider, validated shortcut activity.
* Git hygiene: `.gitignore` excludes generated keys/certs (`*.key`, `*.crt`,
  `*.pk8`, `*.pem`, `*.b64`, `*.der`), signing dirs, local configs/data.
* Homeserver helper: `.env` parser allows only documented keys (prevents
  `PATH`/`IFS`/`BASH_ENV` override). SSH askpass reads the passphrase from the
  environment, not interpolated script text.
* Release/build docs: `docs/RELEASES.md` (signing keys, F-Droid, secrets),
  `docs/REPO.md` (layout), `.github/workflows/README.md`.

## Deployment defaults and warnings

* Server web UI: loopback-only, plain HTTP, basic auth mandatory. Non-loopback
  bind requires `-webui-allow-exposed` and logs a warning. Put TLS/SSH tunnel
  in front if exposed.
* HTTP API: off by default, `127.0.0.1:8008`, bearer token required. Non-loopback
  bind requires explicit UI warning confirmation and sends tokens plaintext.
* Self-signed server cert is ephemeral. Clients should use `-pin`/`-ca` (or
  ACME) for verification. `-insecure` is development-only.
* Client default trust is the server directory. Enable `-require-verified`/
  GUI strict mode and verify peer fingerprints for protection against an
  active malicious server.
* UDP replies from a local app to a server-owned UDP service are a known
  functional gap. CLIENT-to-CLIENT UDP is sealed both ways.
* Existing long-lived tunnels/UDP sockets are not forcibly terminated when
  access is narrowed/revoked in config; new connections are checked and
  removing/restarting the client cuts existing ones (see
  [access-control.md](access-control.md)).

## Tests and verification commands

From the repo root:

```sh
gofmt -l cmd internal
go vet ./... && go vet -tags nogui ./...
go test ./... && go test -tags nogui ./...
go build ./... && go build -tags nogui ./...
go mod verify
go run golang.org/x/vuln/cmd/govulncheck@latest ./...
npm --prefix internal/server/webui test
npm --prefix internal/server/webui run build
npm --prefix internal/server/webui audit
```

Security-sensitive areas also have targeted tests (see the source files/tests
sections in each mechanism document).
