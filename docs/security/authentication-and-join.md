# Authentication and join flow

Every client authenticates with a **composite Ed25519 + ML-DSA-65 identity**.
The auth proof is bound to the exact TLS connection and, for new devices, can
only create a pending join request on a configured secret join path.

## Step 1 - Identity key generation and tokens

Source: `internal/security/identity.go`.

* `GenerateKeyPair` generates:
  * Ed25519 keypair (seed 32 bytes),
  * ML-DSA-65 keypair (`mldsa.GenerateKey(mldsa.MLDSA65())`, seed 32 bytes).
  * composite seed = `ed25519 seed || ml-dsa-65 seed` (64 bytes).
  * composite public key = `ed25519 pub (32) || ml-dsa-65 pub (1952)` (1984
    bytes).
* Public key token: `umbralink-key-v1:ed25519+ml-dsa-65:<raw-std-base64>`
  (`EncodePublicKey`/`ParsePublicKey`, strict canonical base64, length checks,
  ML-DSA key validation).
* Signature token: `umbralink-sig-v1:ed25519+ml-dsa-65:<base64>`.
  `Sign` signs the same message with both halves. `VerifySignature` requires
  **both** to verify. ML-DSA uses the fixed context `"umbralink-v1"`.
* Fingerprint: domain-separated SHA-256 of
  `"umbralink-key-fingerprint-v1\x00" || raw_public_key`, base64
  (`PublicKeyFingerprint`). `ShortKeyID` is its first 12 characters.
* The client's private key is stored encrypted (see
  [local-data-protection.md](local-data-protection.md)).

## Step 2 - Server path gate and session reservation

Source: `Server.Start` mux handler in `internal/server/server.go`.

1. `remoteIP := ipKey(r.RemoteAddr)` normalizes the source (port stripped,
   IPv4-mapped IPv6 unmapped, IPv6 `/64` bucket).
2. `tryBeginSession(remoteIP)` reserves the global/per-IP session slot before
   any path check. At capacity every path gets the same `503` + `Retry-After`.
3. `isJoinPath` is true only if `cfg.Server.JoinPath != ""` and a
   `subtle.ConstantTimeCompare` matches `EffectiveJoinPath()`
   (`EffectiveJoinPath()` is empty when no token is configured).
4. Only `protocol.DefaultPath` (`/umbralink`) and the join path are served.
   Anything else is dropped via `dropRequest` (QUIC connection closed, no HTTP
   reply).
5. `wt.Upgrade` is bounded by `server.auth-timeout`. On failure the connection
   is dropped and the slot released.

## Step 3 - Control stream and TLS channel binding

Source: `Server.handleSession` in `internal/server/server.go`,
`Server.handshake` in `internal/server/session.go`.

1. `handleSession` waits for the client-opened control stream within
   `auth-timeout` (if none arrives, closes the session and releases the slot).
2. `security.AuthChannelBinding(wtsess.SessionState().ConnectionState.TLS)`
   derives a 32-byte exporter value using label
   `"umbralink/auth-channel-binding/v1"` and context `"umbralink/auth/v3"`
   (`internal/security/security.go`). The TLS handshake must be complete.
3. The binding ties the auth signature to this exact TLS connection. Another
   server cannot reuse the signature with a different connection/exporter.

## Step 4 - Hello / HelloAck / Auth

Source: `Server.handshake` (`internal/server/session.go`), client
`Client.Connect` (`internal/client/client.go`), `protocol.Auth.SignPayload`
(`internal/protocol/protocol.go`).

1. Client sends `TypeHello` (app/version/capabilities, bounded to
   `protocol.MaxAuthPayload = 64 KiB`).
2. Server reads Hello with `protocol.DecodeLimited(sess.ctrl,
   protocol.MaxAuthPayload)`, sends `TypeHelloAck` with a fresh 16-byte random
   nonce from `newNonce()` (crypto/rand failure is an error).
3. Client computes the channel binding from its TLS connection and signs:

   ```
   "umbralink/auth/v3\x00"
   || uint16(len(name)) || name
   || uint16(len(created)) || created (decimal)
   || uint16(len(channelBinding)) || channelBinding
   || nonce
   ```

   via `protocol.Auth{...}.SignPayload(ack.Nonce[:], binding)` with
   `security.Sign` (both Ed25519 and ML-DSA-65). `SignPayload` refuses fields
   that do not fit the 16-bit length prefixes.
4. Client sends `TypeAuth{name, pub, created, signature}` (max 64 KiB frame).
5. Server reads Auth with `DecodeLimited`, then calls `verifyAuth`.

## Step 5 - Server verification and rejection semantics

Source: `Server.verifyAuth` in `internal/server/session.go`.

1. Reject missing/empty channel binding.
2. `security.ParsePublicKey(auth.PublicKey)` (canonical token, exact sizes,
   valid ML-DSA key).
3. `security.VerifySignature(pub, auth.SignPayload(nonce, channelBinding),
   auth.Signature)` - both halves must verify.
4. Look up `cfg.ClientByName(auth.ClientName)`:
   * **Registered name:** parse configured key. Canonical keys must match.
     After key match, detailed diagnostics are allowed. Check the signed
     creation claim is not >5 minutes in the future (sanity only). Require a
     server-recorded `CreatedAt` (zero fails closed: re-add the client) and
     reject if `now - CreatedAt > server.key-expiry` (default 90d).
   * **Unknown name:** only on `isJoinPath` are more checks performed
     (future/expired claim, valid name, not the server name), then
     `joinStore.Record(...)`. On the default path unknown names are dropped
     silently.
5. **Silent rejection rule (`errSilentAuthDrop`):** on the default path, every
   failure before a signature is verified against the registered key -
   invalid key/signature, key mismatch, future claim, or unknown name - ends
   the session with no protocol reply. This makes registered and unregistered
   names indistinguishable. Detailed auth errors are sent only after the
   registered key has proven possession, or on the token-protected join path.
6. `handleSession` treats `errSilentAuthDrop` by closing the session without a
   `TypeErr`. Other errors send `TypeErr` + control FIN. Pending-approval sends
   `AuthResult{AwaitingApproval, Fingerprint}` + FIN (no session close capsule,
   so the result is delivered). Test: `join_live_test.go`.

## Step 6 - Registration, live session, and expiry

Source: `Server.handleSession`, `Server.register`,
`Server.armSessionExpiry`, `Server.sessionKeyInvalid` in
`internal/server/server.go`, `Server.controlLoop` in
`internal/server/session.go`.

1. After auth success the server checks the TLS curve is hybrid (fail closed)
   and calls `register(sess, auth.client)`. Under the state lock `register`
   re-validates the **current** config: client still exists, same public key,
   same `CreatedAt`, not expired. A reload that revoked/changed the client
   while the handshake was in flight therefore prevents registration.
2. `register` replaces any previous live session for that name and clears its
   announcements. `unregister` removes it and broadcasts topology.
3. `armSessionExpiry` schedules a timer at `CreatedAt + key-expiry`. When it
   fires it re-checks the live config (reload may have extended expiry or
   removed the client) and closes the session if invalid. `controlLoop` also
   checks `sessionKeyInvalid` on every message.
4. `reloadLocked` evicts removed, re-keyed, `created-at` changed, expired, and
   server-name-changed sessions (see [access-control.md](access-control.md)).
5. On success the server sends `AuthResult{OK, ClientIP, ServerName}`. The
   client records `ServerName` (used later to identify the only plaintext
   server endpoint. See [trust-model.md](trust-model.md)).

## Step 7 - Join requests (onboarding)

Source: `internal/server/join.go`, `handleWebUIJoinApprove`/`Reject` in
`internal/server/webui.go`, `cmd/umbralink/server.go`.

* **Configuration:** `server.join-path` is a 16–24 character token
  (`config.joinTokenRe`); `NewJoinToken()` generates 16 characters from an
  unambiguous alphabet using crypto/rand with rejection sampling (~78 bits).
  `server init` and the Docker entrypoint mint one. An empty token disables
  join requests. `EffectiveJoinPath()` returns `""`, so the default path is
  never treated as a join path.
* **Recording:** only on the join path, after valid signature/name checks,
  `joinStore.Record(auth, remote, expiry)` runs. Requests are keyed by the
  public-key fingerprint. Storage is `join-requests.json` next to the config
  (`0600`, atomic temp+rename, debounced writes).
* **Limits:** cap 256 pending requests (new requests refused at the cap,
  existing not evicted), per-source-IP new-key budget 64/min (IPv6 `/64`
  normalized by `ipKey`), load re-validates fingerprint↔key/name, expired
  entries pruned, `Get` rejects expired entries.
* **Admin approval:** `POST /api/join-requests/approve` (web UI, authenticated +
  CSRF, serialized with `configWriteMu`) re-reads the config, assigns a free
  loopback IP if none supplied (`NextFreeLocalIP`, skipping network/broadcast),
  appends the client with the **server-stamped** `CreatedAt = time.Now()` (the
  client's signed claim never chooses expiry), validates, saves atomically,
  removes the request, and reloads. Reject is also serialized with
  `configWriteMu`.
* **Join endpoint secrecy:** the join path is a bearer secret. It is printed
  by `server init`, shown to authenticated admins in `/api/status`, and printed
  by the runtime banner only when stdout is a TTY. It is not written to the
  log ring. Docker logs omit the token.

## Key source files/tests

* `internal/security/identity.go` - composite keys, tokens, signatures,
  fingerprints
* `internal/security/security.go` - `AuthChannelBinding`
* `internal/protocol/protocol.go` - `Auth.SignPayload`, `AuthResult`,
  `MaxAuthPayload`, `AppProtocol`
* `internal/server/session.go` - `handshake`, `verifyAuth`, `controlLoop`
* `internal/server/server.go` - mux gate, `handleSession`, `register`,
  `armSessionExpiry`, `reloadLocked`
* `internal/server/join.go` - join store, rate limits, persistence
* Tests: `internal/server/auth_test.go`, `join_test.go`,
  `join_live_test.go`, `drop_test.go`, `hardening_test.go`,
  `internal/protocol/protocol_test.go`, `internal/e2e` pairing tests
