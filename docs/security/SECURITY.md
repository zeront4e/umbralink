# Security overview

`umbralink` is a WebTransport (QUIC / HTTP/3 / TLS 1.3) relay with hybrid
post-quantum client identities and client-to-client end-to-end encryption.
This directory is the detailed security reference. Each mechanism is explained
step by step with the source files and functions where it happens.

> This file is the entry point. For user-facing setup see [README.md](../../README.md)
> and [docs/SERVER.md](../SERVER.md) / [docs/CLIENT.md](../CLIENT.md).

## Documentation map

| Topic | Document | What it covers |
|---|---|---|
| Transport encryption & endpoint hardening | [transport-encryption.md](transport-encryption.md) | TLS modes, certificate verification/pinning, hybrid KEX, QUIC/HTTP3 limits, path filtering, silent drops, relay |
| Authentication & join flow | [authentication-and-join.md](authentication-and-join.md) | Composite keys, Hello/Auth handshake, TLS channel binding, key expiry, join path, approval, silent rejection |
| End-to-end encryption | [end-to-end-encryption.md](end-to-end-encryption.md) | Pairing TLS handshake, exporter binding, stream/datagram sealing, AAD, sequence/replay protection, FIN/truncation |
| Trust model & peer verification | [trust-model.md](trust-model.md) | Server directory, manual fingerprint verification, pinning, strict mode, trusted endpoint selection, residual risks |
| Access control | [access-control.md](access-control.md) | Service/access model, topology filtering, data-path authorization, announcements, notifications, status, reload/revocation |
| Local data protection | [local-data-protection.md](local-data-protection.md) | Encrypted identity, file permissions, data-directory validation, server secrets, stores, Android backup/cleartext posture |
| Web UI & HTTP API | [web-ui-and-http-api.md](web-ui-and-http-api.md) | Admin UI auth/CSRF/Host checks/CSP, config write serialization, HTTP API tokens/actions/access logs, secret handling |
| Operational hardening | [operational-hardening.md](operational-hardening.md) | Resource limits, input validation, DoS mitigations, dependency/build/release hardening, known limits |

## Threat model, in one page

### What the relay server can see

* The TLS connection to every client, all client names, loopback IPs, online
  state, and the **access-filtered topology** (peer public keys and the
  services each client may reach).
* The plaintext routing header of client-to-client streams/datagrams
  (`protocol.DataHeader`: protocol, port, target, source) and all ciphertext.
* All traffic to **server-hosted services** and all server control-plane
  messages. Server-hosted services are deliberately server-visible. The server
  is their endpoint.

### What the relay server cannot do

* Read or undetectably modify **client-to-client payloads**: they are sealed
  with ChaCha20-Poly1305 under keys derived from a peer-to-peer TLS 1.3
  handshake (see [end-to-end-encryption.md](end-to-end-encryption.md)).
* Rewrite a data-plane header (port, target, source, protocol): the header is
  authenticated as AEAD additional data on both streams and datagrams.
* Replay streams or datagrams: E2E v2 uses monotonic sequence numbers and
  fixed sliding replay windows (no evicting replay cache).
* Relay a client's authentication signature to another server: the auth
  signature is bound to the TLS exporter of the exact connection.
* Access a restricted service through the relay by forging access: the server
  checks the authenticated source against the current config on every TCP
  stream and UDP datagram, and rewrites the source field.
* Make the client send client-to-client traffic in plaintext: the only
  plaintext endpoint is the server identity learned over TLS, with an empty
  key and no trust-store pin; everything else fails closed.

### What manual verification adds

By default a peer's public key comes from the server directory. The server can
therefore substitute an **unverified** peer's key (or, for a malicious server,
present an unverified peer's service as its own). Comparing a peer's
fingerprint out of band and marking it verified **pins** that exact key. A
later key change is flagged and pairing fails closed against the pinned key.
`RequireVerified` refuses unverified client peers entirely. There is no
automatic trust-on-first-use. See [trust-model.md](trust-model.md).

### Local attacker model

Stores are written atomically with `0600`/`0700` permissions and validated for
ownership/permissions. The client private key is encrypted with a
passphrase-derived scrypt key + AES-256-GCM. A process running as the same
local user (or with root) can read process memory or the unlocked data
directory and is outside the protection boundary. See
[local-data-protection.md](local-data-protection.md).

## Security invariants (short form)

* Composite identity: **both** Ed25519 and ML-DSA-65 must verify.
* Outer transport and E2E pairing require hybrid post-quantum key exchange.
* Client-to-client data has no plaintext fallback. The server never imports
  `internal/e2e` in production code.
* Auth: registered client name + matching key + server-recorded `created-at`
  within `server.key-expiry`; auth signature bound to the TLS connection.
* Default path `/umbralink` serves registered clients only. Join requests are
  recorded only on a configured secret join path (16–24 chars). An empty
  `join-path` disables joins. Unproven auth failures are silent.
* Empty/omitted service `access` is **owner-only**. Configured ports are
  authoritative over dynamic announcements.
* Config reload is atomic and validating. Removed/re-keyed/expired clients and
  server-name changes evict sessions.
* Secrets are never committed, excluded from Docker build contexts, and kept
  out of non-interactive logs where practical.

## Where to change what

| If you change... | Read/update... |
|---|---|
| TLS, ALPN, path filtering, QUIC/session limits, relay | [transport-encryption.md](transport-encryption.md), [operational-hardening.md](operational-hardening.md), `docs/SERVER.md` |
| Identity keys, Hello/Auth, expiry, join path, approval | [authentication-and-join.md](authentication-and-join.md), `docs/SERVER.md`, `docs/configuration.example.yml` |
| Pairing, stream/datagram crypto, AAD, replay/FIN | [end-to-end-encryption.md](end-to-end-encryption.md), `internal/e2e`, `docs/SECURITY` invariants |
| Trust store, GUI verification, strict mode, server endpoint selection | [trust-model.md](trust-model.md), `docs/CLIENT.md` |
| Access lists, services, announcements, notifications, status | [access-control.md](access-control.md), `docs/SERVER.md`, `docs/configuration.example.yml` |
| Identity file encryption, stores, file permissions, Docker/Android secrets | [local-data-protection.md](local-data-protection.md) |
| Web UI, HTTP API, tokens, logs, CSRF/CSP | [web-ui-and-http-api.md](web-ui-and-http-api.md), `docs/HTTP-API.md` |
| Dependencies, build/release scripts, signing, Android manifest | [operational-hardening.md](operational-hardening.md), `docs/RELEASES.md` |

## Verification

For code changes, run at least `gofmt -l cmd internal`, `go vet ./...`,
`go vet -tags nogui ./...`, `go test ./...`, `go test -tags nogui ./...`,
`go build ./...`, `go build -tags nogui ./...`, plus the web UI tests/build
when `internal/server/webui` changes. Security-sensitive changes should add a
regression test next to the changed package and update the relevant document
above.
