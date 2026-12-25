# Web UI and local HTTP API

These are the two browser/HTTP-facing local surfaces. Both default to
loopback-only. The server web UI is plain HTTP with mandatory basic auth, while
the HTTP action API uses bearer tokens and is off by default.

## Server web UI

Source: `internal/server/webui.go`, `webui_config.go`,
`webui_service_requests.go`, `webui_logs.go`, `httpapi_webui.go`, frontend in
`internal/server/webui/src/`.

### Startup and binding

`Server.startWebUI`:
1. Refuses to start if no valid, non-empty web UI secret file is found (fail
   closed. There is no unauthenticated mode).
2. Binds `Options.WebUIListen` (default `127.0.0.1:7243`; `"off"` disables).
   If the actual listener is not loopback, it is disabled unless
   `Options.WebUIAllowExposed` (`-webui-allow-exposed`) was explicitly set.
   An exposed bind logs a plain-HTTP warning.
3. Builds `http.Server` with read/header/write/idle timeouts and
   `MaxHeaderBytes = 16 KiB`, and the handler chain:
   `webUIHeaders(webUIHostCheck(webUIAuth(webUICSRF(mux))))`.
4. Embeds the page/JS/CSS/logo (Preact bundle built from `webui/src` into
   `webui/dist`); source maps disabled.

### Request gate (step by step)

1. **Security headers (`webUIHeaders`)**: `X-Frame-Options: DENY`,
   `Content-Security-Policy` (`default-src 'self'`. Scripts/styles self-hosted
   except Google Fonts stylesheet/fonts. `frame-ancestors 'none'`,
   `base-uri 'none'`, `form-action 'self'`, `connect-src 'self'`),
   `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`,
   `Cache-Control: no-store` on page/API/assets.
2. **Host/Origin (`webUIHostCheck`)**: `Host` must be `localhost`, a loopback
   IP literal (127.0.0.0/8 or ::1, checked by `isLoopbackHost`); a
   non-loopback `Origin` is refused with 403. This blocks DNS rebinding and
   cross-origin requests before auth. The logo (`/logo.png`) is the only
   unauthenticated asset.
3. **Auth (`webUIAuth`)**:
   * secret file is re-read per request (rotation without restart). Missing/
     empty/invalid/insecure file -> 503/401 fail closed;
   * missing `Authorization` header -> 401 and **not counted** as a password
     guess (prevents cross-site no-cors requests from locking the admin out);
   * wrong credentials are rate-limited per `ipKey(RemoteAddr)` in a sliding
     5-minute window (`webuiAuthFailLimit = 10`); lockout returns 429 +
     `Retry-After: 60`. The limiter map is capped at 4096 with eviction of the
     coldest non-locked entries;
   * `webuiSecretMatches` decodes exactly 64 hex digits, hashes the candidate
     with SHA-256 and compares in constant time; malformed stored content
     matches nothing.
4. **CSRF (`webUICSRF`)**: every non-GET `/api/` request must carry
   `X-Umbralink-CSRF: umbralink` (403 otherwise). The bundled frontend sends it
   on all mutating fetches, including validation.
5. **Secret file lookup (`readWebuiSecret`)**: explicit path, else config dir,
   then executable dir, then CWD. Only a small regular non-symlink file (≤1
   KiB, not group/other-accessible on Unix) is accepted. Open is verified with
   `os.SameFile`.

### Admin endpoints and config write serialization

* `GET/POST /api/config` raw YAML. `GET/POST /api/config/structured` structured
  JSON. `POST /api/config/validate` (no write).
* Writes require a content-hash `revision` from load. Under `configWriteMu`
  the handler re-reads the current file/config, rejects a stale revision with
  409, validates with `config.Load`/`Validate`, writes atomically (`0600`,
  temp+fsync+rename), then calls `reloadLocked` while still holding the lock.
  `stampClientCreatedAt` preserves existing server-recorded registration
  times and stamps new clients with now.
* Join approve/reject and service-request accept/reject also take
  `configWriteMu`. Approve re-reads the join request under the lock, assigns
  the next free loopback IP, stamps `CreatedAt`, validates, saves, removes the
  request, reloads. Service accept forces owner-only access and re-checks
  conflicts. Reject is serialized with accept so they cannot race.
* `/api/join-path/regenerate` takes the same lock and mints a fresh
  `config.NewJoinToken` (16+ chars).
* `/api/status` returns join endpoint/path only to authenticated requests.
  `/api/logs` returns the bounded log ring. `/api/http-api*` manages the local
  HTTP API tokens/settings. `/api/join-requests` and `/api/service-requests`
  list pending requests.
* Config reloads from the file watcher acquire the same `configWriteMu` via
  `Server.reload`, preventing a stale watcher read from overwriting a newer
  web UI save.

### Logs and output safety

* `logRing` keeps the last 1000 lines and caps each line at
  `webuiLogMaxLineBytes = 2048`; `writeWebUI` splits lines safely.
* Peer/attacker-influenced log text is sanitized/capped (`sanitizeLog`,
  `sanitizeLogValue`), control-loop and pre-auth logs are rate-limited, and the
  join endpoint is not logged to the ring or non-interactive logs.
* Frontend: Preact renders server strings as text (no
  `dangerouslySetInnerHTML`/`eval`). CSP disallows inline scripts. Icons are
  restricted to base64 PNG data URLs in `utils.js`. External links use
  `noopener noreferrer`.

## Local HTTP API

Source: `internal/httpapi/*.go`, server adapter
`internal/server/httpapi_adapter.go` + `httpapi_webui.go`, client adapter
`internal/ui/httpapi.go` + `httpapisettings.go` + `httpapi_notify.go`, docs
`docs/HTTP-API.md`.

### Defaults and listener

* Disabled by default, default `127.0.0.1:8008` (`DefaultSettings` in
  `internal/httpapi/store.go`). `ValidateSettings` requires an IP literal and
  port 1–65535. Non-loopback binds require an explicit confirmation in the UI
  (warning explains plain HTTP exposes tokens). `Status().LoopbackOnly`
  reports the **actually running** listener, not merely desired settings.
* State is `http-api.json` (`0600` atomic. Corrupt state fails closed).
  `http-api-access.jsonl(.1)` is `0600`, bounded/rotated. Wrong/trailing state
  data is rejected. Token IDs must be 16 hex chars.
* `Manager` listeners have read/header/write/idle timeouts and 16 KiB max
  headers.

### Token lifecycle and authentication

1. Tokens are created only in the authenticated UI. `AddToken` generates 32
   random bytes (`ulapi_v1_` + base64url) and 8 random bytes for the ID.
2. Only a domain-separated SHA-256 hash is stored
   (`hashToken`: `"umbralink-http-api-token-v1\x00" + token`). The plaintext is
   shown once and never logged/stored.
3. `Store.Authenticate` requires the `ulapi_v1_` prefix, hashes the candidate,
   and compares in constant time against **all** stored hashes (no early exit,
   constant work). Revocation deletes the record immediately.
4. `Manager.handleAction` authenticates **before** method/action lookup, so an
   unauthenticated caller cannot enumerate action names. Tokens are only
   accepted via `Authorization: Bearer` (never query params).

### Action handling

* Routes: `/api/docs` and assets (read-only Swagger UI), `/api/openapi.json`
  (read-only schema), `/api/v1/actions/<name>` (POST only).
* Body limit 1 MiB (`http.MaxBytesReader`). Strict JSON decoder rejects unknown
  fields/trailing data/non-objects. Actions validate content type/arguments
  via the shared registry (`internal/httpapi/actions.go`). Action failure
  returns a stable Problem response.
* Security headers on every response (`nosniff`, `X-Frame-Options: DENY`,
  `no-referrer`, `no-store`, CSP on docs).
* Access log records time, sanitized/capped endpoint, status, duration, remote
  host, token ID only (never bodies/query/Authorization/token secret). Method
  and endpoint/ID are sanitized before logging so decoded `%0a` cannot inject
  log lines into the server log ring.

## Secret handling outside the UIs

* `umbralink server webui-secret` generates a 64-character unbiased random
  password, prints it once, stores only its SHA-256 hex hash (`0600` atomic).
* `server init` generates a join token and a web UI password hash. Prints the
  password once and writes the hash next to the config.
* `umbralink peers verify ... -key ...` pins an exact key. `keygen` writes only
  encrypted identity and prints public material. CLI passphrases: `-password`
  is visible in argv (warned). Prefer `-password-stdin`/`UMBRALINK_PASSWORD`
  or the interactive prompt.
* Docker first boot writes the web UI plaintext password once to a `0600`
  file (not container logs), stores its hash in `server-webui-secret.txt`, and
  hashes without a trailing newline. The join token is not logged.
* Release/workflow secret hygiene and signing-key exclusion are covered in
  [operational-hardening.md](operational-hardening.md).

## Tests

`internal/server/webui_test.go`, `webui_logs_test.go`,
`webui_service_requests_test.go`, `join_webui_test.go`, `drop_test.go`,
`internal/httpapi/*_test.go` (auth/body/JSON/access-log tests),
`internal/server/webui/test/` (Preact utility/access tests).
