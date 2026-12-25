# End-to-end encryption (client-to-client)

Client-to-client TCP streams and UDP datagrams are encrypted end-to-end
between the two clients. The relay server sees only the plaintext routing
header and ciphertext. E2E wire version is **2**. Pairing ALPN is
`umbralink-e2e/2`. There is no plaintext fallback.

Server-hosted services are different: the server is their endpoint and sees
that traffic in plaintext under transport TLS.

## Overview of the pieces

| Piece | File | Main functions/types |
|---|---|---|
| Pairing TLS handshake | `internal/e2e/pairing.go` | `PairInitiator`, `PairResponder`, `runPairing` |
| Key derivation & datagrams | `internal/e2e/keys.go` | `NewPair`, `SealDatagram`, `OpenDatagram`, `replayWindow` |
| Stream record layer | `internal/e2e/stream.go` | `OpenStream`, `AcceptStream`, `Stream.Read/Write`, `CloseWrite` |
| Client routing/management | `internal/client/peer.go`, `internal/client/client.go` | `peerManager`, `openDataStream`, `handleIncomingStream`, `datagramLoop` |
| Relay routing | `internal/server/server.go` | `routeClientStream`, `routePairing`, `routeClientDatagram` |

## Step 1 - Deciding to pair

Source: `Client.openDataStream` / `sendDatagram` and `peerManager.ensure` in
`internal/client/client.go` / `peer.go`.

1. Outgoing packets to a target peer call `peerManager.ensure(ctx, target)`.
2. `ensure` resolves the expected peer key through
   `TrustStore.ExpectedKey`:
   * unverified peer -> advertised topology key,
   * verified peer -> the **pinned** key (state `changed` if the advertised key
     differs).
3. `RequireVerified` (live flag) refuses unverified/changed peers.
4. If no pairing exists, `initiate` opens a `ProtoPair` stream to the target
   via `Client.openPairStream` (header: target name, source = own name, port 0)
   and runs `e2e.PairInitiator`. The target's `handleIncomingStream` routes
   `ProtoPair` to `peerManager.accept`, which runs `e2e.PairResponder`.
5. Pairing handshakes are bounded (`e2e.PairingTimeout = 15s`), the relay
   limits pairing streams per client (2 concurrent / 10 starts per minute,
   `internal/server/pairing.go`), and the target bounds concurrent incoming
   pairings. Pairings are stored per peer. A peer can keep at most
   `maxPairsPerPeer = 8`.
6. A pairing is never installed if topology, trust/store epoch, or manager
   invalidation changed during the handshake (`peerManager.storePair`,
   `pairingStillValidLocked`). Failed pairing = the data path fails closed; it
   never falls back to plaintext.

## Step 2 - Mutually authenticated TLS 1.3 pairing handshake

Source: `internal/e2e/pairing.go` - `PairInitiator`, `PairResponder`,
`runPairing`; certificate verification in `internal/security/security.go` -
`GenerateIdentityCert`, `VerifyPeerCertificate`.

1. Each side generates an ephemeral self-signed ML-DSA-65 identity certificate
   (`GenerateIdentityCert`) using the ML-DSA half of its composite identity
   key, with CN and DNS SAN = client name, validity 1h.
2. TLS config (`PairInitiator`/`PairResponder`):
   * `MinVersion = TLS 1.3`, `SessionTicketsDisabled = true`,
     `NextProtos = [PairingALPN]` (`umbralink-e2e/2`).
   * `CurvePreferences = security.DefaultCurvePreferences`.
   * Initiator uses `InsecureSkipVerify: true` **only** because
     `VerifyConnection` calls `security.VerifyPeerCertificate(peerCert,
     expectedPub, expectedName)`.
   * Responder requires a client cert (`tls.RequireAnyClientCert`) and runs
     the same `VerifyConnection` check against the initiator's expected key.
3. `VerifyPeerCertificate` requires exactly one certificate, matching CN,
   matching DNS SAN, a valid self-signature (`CheckSignature`, not CA-chain
   validation), and the exact ML-DSA-65 public key from the expected composite
   identity key.
4. After the handshake, `runPairing` checks:
   * negotiated ALPN == `umbralink-e2e/2`,
   * negotiated curve is hybrid (`security.IsHybridCurve`),
   * names fit 16-bit length prefixes.
   Failure closes the stream.
5. Exporter: `state.ExportKeyingMaterial("umbralink-e2e-v2",
   exporterContext(initiator, responder), 32)`. The context is
   `"umbralink/e2e/handshake/v2\x00"` followed by length-prefixed initiator and
   responder names, binding both identities and roles into the secret.

## Step 3 - Identity-frame proof and key derivation

Source: `internal/e2e/pairing.go` (`peerAuthPayload`, `verifyIdentityFrame`),
`internal/e2e/keys.go` (`NewPair`).

1. Pairing ID/secret: `NewPair(exporter, role)` derives via HKDF-SHA256:
   * `PairID` = 16 bytes (`"umbralink/e2e/pairing-id/v1"`),
   * `secret` = 32 bytes (`"umbralink/e2e/pair-secret/v1"`).
2. Each side signs:
   ```
   "umbralink/e2e/peer-auth/v2\x00" || exporter || PairID
   || uint16(len(initiator)) || initiator
   || uint16(len(responder)) || responder
   ```
   with its **full composite** identity key (`security.Sign`). The payload
   binds the TLS transcript, pairing ID, and both role names.
3. Identity frames are length-prefixed JSON (`name`, `key` token, `sig`) and
   exchanged in a fixed order (initiator writes first, responder answers) to
   avoid deadlock.
4. Each side verifies the peer frame: name equals expected peer, `key` parses
   and equals the expected composite public key, and the composite signature
   verifies over `sigPayload`. Any mismatch discards the pairing.
5. Datagram keys are direction-separated: `dgramSend` uses
   HKDF(secret, label `"umbralink/e2e/datagram/v1/" + sender role direction`),
   `dgramRecv` uses the opposite direction. The `Pair` records whether it is
   initiator or responder (`Role`) and keeps independent send counters and
   receive windows.

## Step 4 - TCP data streams

Source: `internal/e2e/stream.go`.

1. `Pair.OpenStream(raw, headerAAD)`:
   * allocates a monotonic stream sequence number (`streamSeq` atomic),
   * generates a random 16-byte salt,
   * writes the prefix once:
     `Version(2) | PairID(16) | Seq(8 BE) | Salt(16)`.
2. `Pair.AcceptStream(raw, prefix, headerAAD)`:
   * checks version and pairing ID,
   * checks/replays the stream sequence with
     `streamRecvWin.accept(prefix.Seq)` (fixed 4096-sequence sliding window;
     older/duplicate sequence numbers are rejected with `ErrReplay`),
   * derives per-direction keys:
     `HKDF-SHA256(secret, salt, "umbralink/e2e/stream/v1/" + DirOpener or
     DirAcceptor)`.
   The opener writes with `DirOpener` and reads with `DirAcceptor`; the
   acceptor writes with `DirAcceptor` and reads with `DirOpener`.
3. Record format:
   * 4-byte big-endian ciphertext length,
   * ChaCha20-Poly1305 sealed plaintext: `record type (1 byte: data=0, FIN=1)`
     + payload, total plaintext ≤ `MaxPlaintextRecord = 32 KiB`.
   * Nonce = 4 zero bytes + 8-byte big-endian per-direction record counter
     (starts 0). A reordered/duplicated/dropped record fails authentication
     because the counter is implicit in the nonce.
   * AAD = `prefix || DataHeader.AAD() || uint32(ctLen)`. The routing header
     (`Proto`, `Port`, `Target`, `Source` canonical encoding from
     `protocol.DataHeader.AAD`) is authenticated on every record, so the relay
     cannot change port/target/source/source-spoof undetected.
4. Authenticated FIN and truncation:
   * `CloseWrite` seals an empty `recordFIN` record, then closes only the send
     side (WebTransport `Close`/FIN).
   * `Read` returns `io.EOF` only after a valid FIN record. A bare transport
     EOF (or reset) is reported as `ErrTruncated`, never clean EOF.
   * `Close` is a hard teardown and does not fabricate a FIN.

## Step 5 - UDP datagrams

Source: `internal/e2e/keys.go` - `SealDatagram`, `OpenDatagram`,
`DatagramPairID`, `replayWindow`.

1. Wire format:
   `Version(2) | PairID(16) | nonce(12) | ciphertext`.
   Nonce = 4 zero bytes + 8-byte big-endian sender counter.
2. Sender uses its direction-specific `dgramSend` AEAD, monotonically
   incremented counter, and `DataHeader.AAD()` as additional data.
3. Receiver validates version, length, pairing ID, and reserved nonce zero
   bytes. Decrypts with its `dgramRecv` AEAD and the received header AAD; then
   checks the counter with its 4096-entry sliding receive window. Duplicate
   or older-than-window counters return `ErrReplay`.
4. No nonce cache eviction: an old datagram replayed after any number of newer
   ones is rejected. Direction-separated keys also prevent reflected
   datagrams from decrypting.

## Step 6 - Client-side data-plane integration

Source: `internal/client/client.go`, `peer.go`, `listeners.go`; protocol header
in `internal/protocol/protocol.go`.

* **Outgoing stream (`openDataStream`):** if target is the authenticated server
  peer, stream stays transport-encrypted. Otherwise it ensures a pairing and
  wraps the WebTransport stream with `pair.OpenStream(..., headerAAD)`.
* **Outgoing datagram (`sendDatagram`):** same split. Client-to-client payload
  is sealed with `pair.SealDatagram(headerAAD, payload)` before sending.
* **Incoming stream (`handleIncomingStream`):** requires `Target == self`,
  non-empty source != self and not the server peer, port in
  `exposedService(ProtoTCP, port)`, then reads the E2E prefix, looks up the
  pairing by pair ID **and** source peer, calls `pair.AcceptStream` with the
  received header AAD, and only then dials the local service (bounded header/
  prefix deadline + concurrency cap).
* **Incoming datagram (`datagramLoop`):** requires `Target == self`, valid
  source, `DatagramPairID`, a pairing owned by that source peer, and
  `pair.OpenDatagram(header.AAD(), payload)`; then `listeners.udpIncoming`
  checks the port is one of this client's exposed UDP services. Plaintext
  server->client UDP is not accepted.
* **Only plaintext endpoint:** `isServerPeer(name)` in `internal/client/peer.go`
  returns true only if `name == AuthResult.ServerName` (learned over the
  authenticated TLS session), the topology entry has `IsServer` and an empty
  `Key`, and the trust store has no pinned key for that name. The
  topology-only `IsServer` flag is never trusted by itself.
* The server relay ignores client-supplied source fields and re-encodes the
  authenticated source name when forwarding a stream/datagram to the target.
  The server must **never** import `internal/e2e` in production code.

## What E2E does and does not protect

* Protects payload confidentiality/integrity, route-header integrity, and
  replay resistance against the relay server and network attackers.
* Does not hide metadata from the server: peer names, target/source/port,
  timing, sizes, and the fact that traffic exists.
* Does not protect against a malicious **peer** (the peer holds the same pair
  secret) or against a malicious server substituting an **unverified** peer's
  key (use manual verification/pinning; see [trust-model.md](trust-model.md)).
* Does not protect server-hosted services (deliberately server-visible).
* A relay can always drop, delay, or truncate traffic (truncation is detected,
  not prevented).

## Compatibility and tests

* E2E v2 and pairing ALPN `umbralink-e2e/2` are incompatible with v1. Mixed
  builds fail closed.
* Tests: `internal/e2e/e2e_test.go` (round trip, AAD binding, tamper, wrong
  cert/name, datagram), `internal/e2e/replay_test.go` (immediate replay,
  replay after window advance, out-of-order in window), plus `e2e_test.go`
  pairing identity/curve checks.
