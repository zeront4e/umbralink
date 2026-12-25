# Transport encryption and endpoint hardening

The outer connection is WebTransport: HTTP/3 over QUIC with TLS 1.3. It
protects control-plane messages, server-hosted service traffic, and the
client-to-client ciphertext. It is **not** the same as the client-to-client
end-to-end layer (see [end-to-end-encryption.md](end-to-end-encryption.md)).

## Step 1 - Protocol and paths

* Application protocol: `protocol.AppProtocol = "umbralink/4"` in
  `internal/protocol/protocol.go`. The server advertises it in
  `webtransport.Server.ApplicationProtocols` (`internal/server/server.go`,
  `Start`). The client uses it in `internal/client/client.go`, `New`
  (`webtransport.Transport.ApplicationProtocols`). Version 4 means the auth
  payload includes TLS channel binding. Older ALPNs cannot connect.
* Default endpoint path: `protocol.DefaultPath` (`/umbralink`). A configured
  join token adds `"/" + token` through
  `config.ServerConfig.EffectiveJoinPath()` (`internal/config/config.go`).
* Client URL construction: `Client.URL()` in `internal/client/client.go`.

## Step 2 - Server certificate modes

`Server.buildTLS` in `internal/server/server.go` selects one of three modes:

1. **ACME (Let's Encrypt, in-process):** `server.tls.acme-domain` is set.
   `newACMEManager` in `internal/server/acme.go` wraps certmagic with an HTTP-01
   challenge listener (`acme-http-port`, default 80). `Start` calls
   `ensureIssued` before binding the QUIC listener and refuses to start if
   issuance fails (no self-signed fallback). TLS 1.3 and
   `security.DefaultCurvePreferences` are set on that branch.
2. **Static cert/key:** `server.tls.cert` + `server.tls.key` (both required,
   `self-signed: false`). Loaded by `security.LoadServerCert`
   (`internal/security/security.go`). Config validation rejects half-configured
   cert/key pairs.
3. **Generated self-signed:** the default. `security.GenerateSelfSignedCert`
   creates an ephemeral **ML-DSA-65** certificate with the server name/SANs
   from `server.tls` (defaults `localhost` + `127.0.0.1`, validity 24h). The
   fingerprint is printed at startup and exposed by `Server.Fingerprint`.

Every branch sets:
* `tls.Config.MinVersion = tls.VersionTLS13`
* `CurvePreferences = security.DefaultCurvePreferences`
  (`X25519MLKEM768`, `SecP256r1MLKEM768`, `SecP384r1MLKEM1024`, `X25519` in
  preference order. Hybrid groups first).

## Step 3 - Client verifies the server

The CLI builds options in `cmd/umbralink/client_common.go` (`clientTLSConfig`,
`clientTLSOptions`) and calls `security.ClientTLSOptionsToConfig` in
`internal/security/security.go`.

| Mode | How it works | Source |
|---|---|---|
| System roots (default) | Normal `crypto/x509` verification against the OS trust store; `ServerName` = configured host/override. | `ClientTLSOptionsToConfig` |
| `-ca FILE` | Uses a PEM CA bundle as `RootCAs` instead of system roots. | same |
| `-pin BASE64` | Constant-time SHA-256 comparison of the **leaf DER certificate** in `VerifyConnection`; `InsecureSkipVerify` is set only because the pin callback does the verification. A mismatch returns `*security.PinMismatchError`. | same, `PinMismatchError` |
| `-insecure` | Explicit development-only skip of certificate verification. Never the default. | same |

A pin mismatch is classified as a permanent client error in
`client.IsPermanentError` (`internal/client/keeper.go`), so the GUI does not
retry it forever. Certificate verification happens before the WebTransport
upgrade. No application data is sent to an unverified server.

## Step 4 - Hybrid key exchange is enforced, not just preferred

`security.IsHybridCurve` recognises the hybrid ML-KEM groups.

* **Client:** `Client.Connect` reads
  `sess.SessionState().ConnectionState.TLS.CurveID` immediately after the
  WebTransport dial and aborts before sending Hello/Auth if it is not hybrid
  (`internal/client/client.go`).
* **Server:** `handleSession` in `internal/server/server.go` refuses a
  non-hybrid session after auth (logs and closes with an error). The client
  already refuses first, so a downgraded client never sends credentials.
* **E2E pairing** has its own separate hybrid check (see
  [end-to-end-encryption.md](end-to-end-encryption.md)).

## Step 5 - QUIC/HTTP3 resource and probe hardening

In `Server.Start` (`internal/server/server.go`):

* `http3.Server` uses `http3.ConfigureTLSConfig(s.tlsCfg)`,
  `MaxHeaderBytes = 16 KiB`, `QUICConfig` with datagrams, stream-reset partial
  delivery, `KeepAlivePeriod = 20s`, `MaxIdleTimeout = 90s`.
* `s.h3.ConnContext` stores the `*quic.Conn` in the request context
  (`connCtxKey`) so `dropRequest` can close it without writing a response.

`Server.serveQUIC` (instead of the stock `ListenAndServe`) runs a custom
`quic.Transport` with:

* `ConnContext: s.quicConnContext` - enforces a **global** cap of
  `2 × max-sessions` and a **per-IP** cap of `2 × max-sessions-per-ip` at the
  QUIC layer, before any HTTP/3 request exists. The slot is released when the
  QUIC connection context ends. IPs use `ipKey` (`internal/server/join.go`):
  port stripped, IPv4-mapped IPv6 unmapped, IPv6 bucketed by `/64`.
* `VerifySourceAddress: s.quicValidator.verify` - if more than 200 new QUIC
  connections per second arrive, new connections must pass QUIC Retry address
  validation (`quicSourceValidator`).
* Accepted connections are served by `s.wt.ServeQUICConn(qconn)`.

## Step 6 - Path gate and silent drop

The mux is a single `HandleFunc("/")` in `internal/server/server.go`:

1. `tryBeginSession(remoteIP)` reserves a global/per-IP session slot **before**
   path comparison. At saturation every path gets the same `503` +
   `Retry-After: 5`. This prevents 503-vs-drop from confirming a join token.
2. `isJoinPath` is true only when `server.join-path` is non-empty **and** a
   constant-time compare matches `EffectiveJoinPath()`.
3. Only the default path or the configured join path is served. Anything else
   releases the slot, logs a rate-limited sanitized line, and calls
   `dropRequest`.
4. `dropRequest` closes the QUIC connection with an empty application error.
   The http3 response flush then fails, so no HTTP status is delivered: unknown
   paths and non-WebTransport requests (e.g. plain HTTP/3 probes) look like a
   network failure rather than 404/400. (Never call
   `HTTPStreamer.HTTPStream()` here. Its internal flush writes a 200.)
5. The WebTransport `Upgrade` is bounded by `server.auth-timeout` with a timer
   that drops the QUIC connection if the client stalls the upgrade.
6. On upgrade failure the session slot is released and the connection is
   dropped. On success `handleSession` owns the slot until the session ends.
   Error/pending sessions stay counted through their teardown grace period.

Join path semantics are detailed in
[authentication-and-join.md](authentication-and-join.md).

## Step 7 - Session limits and streams

* `tryBeginSession`/`releaseSession` (`internal/server/server.go`) bound
  in-flight sessions globally (default 512) and per source IP (default 32).
* `handleSession` waits for the first control stream within `auth-timeout`;
  then runs the auth handshake. `acceptClientStreams` caps client-opened data
  streams at `maxStreamsPerSession = 256` per session. Exceeded streams are
  cancelled.
* `routeClientStream` sets a 5s read deadline for the data-plane header, clears
  it before relaying, counts server-opened relay streams against the
  destination session, and aborts on all early returns.
* Client side: `acceptStreamsLoop` bounds concurrent incoming handlers
  (`maxIncomingClientStreams = 256`) and `handleIncomingStream` bounds the
  header/prefix read (`incomingHeaderTimeout = 5s`). Stalled streams are
  cancelled.

## Step 8 - Relay correctness and data-plane routing

`Server.relay` in `internal/server/server.go` (and the matching client
`relay`) copies both directions with `io.Copy`:

* clean EOF on one direction half-closes only the far side
  (`CloseWrite()` for local TCP, `Close()` for WebTransport streams, which is
  the send FIN),
* both sides are torn down only after both directions finish or a hard error
  occurs. Hard teardown cancels both WebTransport directions
  (`abortStream` / `CancelRead`/`CancelWrite`).

Routing is access-controlled in `routeClientStream`/`routeClientDatagram`
(see [access-control.md](access-control.md)). The server ignores the client's
claimed source name and re-encodes the authenticated name when forwarding.
Pairing streams are routed through `routePairing` (port 0, live target, not
self/server, rate-limited). For client-to-client traffic the server sees only
the routing header and ciphertext.

## What transport TLS does and does not protect

* Protects: all control messages, server-hosted service traffic, and the
  client-to-client E2E ciphertext in transit from network attackers. Verifies
  the server to the client (CA/pin) and the client to the server (composite
  auth).
* Does not hide from the server: the fact that a client connected, its name,
  topology, server-hosted services, or client-to-client routing headers.
* Does not replace E2E: a malicious relay can read anything sent to a
  server-hosted service and can drop/delay traffic. Client-to-client payloads
  remain encrypted.

## Key source files/tests

* `internal/server/server.go` - `Start`, `serveQUIC`, `quicConnContext`,
  `quicSourceValidator`, `dropRequest`, `handleSession`, `relay`,
  `acceptClientStreams`, `routeClientStream`
* `internal/security/security.go` - `DefaultCurvePreferences`,
  `IsHybridCurve`, `GenerateSelfSignedCert`, `ClientTLSOptionsToConfig`,
  `PinMismatchError`
* `cmd/umbralink/client_common.go` - `clientTLSConfig`/`clientTLSOptions`
* `internal/server/acme.go` - ACME issuance/lifecycle
* Tests: `internal/server/drop_test.go`, `sessionlimit_test.go`,
  `internal/security/security_test.go`, `internal/server/acme_test.go`
