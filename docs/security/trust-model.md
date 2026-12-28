# Trust model and peer verification

## Trust anchor: server directory by default

Source: `internal/server/registry.go` (`buildTopologyLocked`),
`internal/client/peer.go` (`onTopology`, `expectedKey`),
`internal/client/trust.go`.

The server includes every configured client's composite public-key token in
the topology (`protocol.Peer.Key`). By default, clients authenticate a peer
against that server-supplied key. This protects against a **passive** relay
and network attackers, but an actively malicious relay can replace an
unverified peer's advertised key or present an unverified peer's service as
its own. Manual verification closes that gap.

The only peer that may be spoken to in plaintext is the **server endpoint**
itself:
* the server name comes from `AuthResult.ServerName` over the TLS-authenticated
  session,
* `Client.isServerPeer` additionally requires a topology entry with that name,
  `IsServer: true`, an empty `Key`, and no pinned key in the trust store,
* any other peer (including a server-flagged peer with a key) is always reached
  end-to-end and fails closed if pairing fails.

## Manual verification, states, and pinning

Source: `internal/client/trust.go`, `internal/client/peerinfo.go`,
`internal/client/peer.go`, GUI `internal/ui/peertrust.go`, CLI
`cmd/umbralink/peers.go`.

* Trust records are stored per `(server scope, peer name)` in `trust.json` in
  the client data directory. Each record stores the canonical key token,
  fingerprint, first/last seen, and `verified-at` (zero = unverified).
* States (`TrustState`):
  * `unverified` - no manual decision. Use the server-advertised key,
  * `verified` - user marked this exact key. It is pinned,
  * `changed` - a verified record exists but the server advertises a different
    key.
* Keys are canonicalized with `security.ParsePublicKey` /
  `EncodePublicKey` in `Verify`, `RecordSeen*`, `State`, and `ExpectedKey`, so
  whitespace/non-canonical spellings cannot fake a key change. The store is
  capped at `maxTrustEntries = 4096`.
* Server scope is canonicalized by `client.ServerScope` (lowercase host,
  canonical IP, bracketed IPv6 unwrapped, trailing FQDN dot stripped, port
  included. Default port 8443). CLI and GUI use the same scope function.
* **Verify flow (GUI):** `internal/ui/peertrust.go` shows the fingerprint from
  the topology. `Client.VerifyPeerKey(name, key)` pins exactly the key whose
  fingerprint was displayed (never a re-read of the live key), validates it,
  persists via `TrustStore.Verify`, bumps the trust epoch, and invalidates that
  peer's pairings. CLI: `umbralink peers verify -server ... -peer ... -key ...`
  calls the same store. `forget` removes the record.
* **Pairing behavior:** `peerManager.ensure` asks
  `TrustStore.ExpectedKey`. A verified peer is authenticated against the
  pinned key. If the server advertises a different key, state is `changed`.
  Pairing authenticates against the pinned key and therefore fails unless the
  peer really holds it. `initiate` and `accept` both enforce this.
* **Strict mode:** `RequireVerified` (`-require-verified` / GUI Settings)
  refuses peers whose state is not `verified` in both `initiate` and `accept`.
  The GUI calls `Client.SetRequireVerified` on the live client. Enabling it
  bumps the manager epoch and `enforceStrict` immediately drops unverified
  pairings, not just future connections.
* **In-flight race protection:** every pairing captures manager/trust epochs
  and expected key. `storePair` / `ensure` re-check topology, expected key,
  trust epoch, and strict mode before installing a pair. `invalidate`
  (called on verify/forget) bumps the manager epoch, so a handshake started
  under an old key cannot be installed after a pin change.
* **Pairing cache bounds:** at most 8 pairs per peer. Older secondary pairings
  are discarded.

## Server-hosted services and the plaintext boundary

Server-hosted services terminate at the server and are visible to it by
design. Access to them is controlled by server config (see
[access-control.md](access-control.md)). Verifying a peer does not encrypt
server-hosted traffic.

## Residual risks / limits

* **Unverified peers:** the server directory is trusted by default. If the
  server is actively malicious and the peer has not been verified out of band,
  it can impersonate that peer for client-to-client traffic. Verify peers and
  use `RequireVerified` where that matters.
* **Server identity assertion:** `AuthResult.ServerName` is asserted by the
  server over the authenticated TLS session, not cryptographically bound to a
  directory identity. The server controls the topology, so it can label an
  **unverified** peer's service as its own. A pinned/verified peer name is
  never treated as the plaintext server endpoint (`isServerPeer` checks the
  pin).
* **Local trust store:** `trust.json` is user-owned and mode `0600`. A local
  attacker with the same user privileges can modify it (and process memory).
  See [local-data-protection.md](local-data-protection.md).
* **Verification is manual only:** no automatic trust-on-first-use. Manual
  comparison of fingerprints is required to make a peer verified.
* **Key change is fail-closed:** a changed key is reported and pairing attempts
  use the pinned key (failing if the real peer no longer has it) until the
  user re-verifies or forgets the peer.

## Key source files/tests

* `internal/client/trust.go` - `TrustStore`, `State`, `ExpectedKey`,
  `PinnedKey`, `Verify`, `Forget`, `Epoch`
* `internal/client/peer.go` - `peerManager`, `ensure`, `initiate`, `accept`,
  `storePair`, `pairingStillValidLocked`, `enforceStrict`, `isServerPeer`,
  `ServerScope`
* `internal/client/peerinfo.go` - `PeerInfos`, `VerifyPeerKey`, `ForgetPeer`,
  `RequireVerified`, `SetRequireVerified`
* `internal/ui/peertrust.go`, `cmd/umbralink/peers.go` - user flows
* Tests: `internal/client/trust_test.go`, `security_hardening_test.go`,
  `security_fixes_test.go`, `internal/ui` audit tests
