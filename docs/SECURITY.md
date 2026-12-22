# Security: end-to-end encryption & peer verification

Tunnels **between clients** are end-to-end encrypted. The relay server
forwards only an opaque routing header and ciphertext, it can never read,
modify, or replay the payloads. Services **hosted by the server itself** are
deliberately *not* end-to-end encrypted: the server is the endpoint and is
supposed to see them.

## How it works

* On connect, a pair of clients performs **one mutually authenticated TLS 1.3
  handshake** per peer pair, over a relayed stream. The handshake uses hybrid
  post-quantum key exchange and an ephemeral ML‑DSA‑65 certificate whose
  public key must be exactly the peer's identity key, both sides then sign the
  TLS exporter with their **full composite identity key**, binding the session
  to both identities.
* Every subsequent TCP stream and UDP datagram between the two clients is
  sealed with **ChaCha20‑Poly1305** under a symmetric key derived from that
  handshake. There is **no per-connection asymmetric crypto** and **no
  plaintext fallback** — if a pairing cannot be established, the tunnel fails
  closed.

## Trust model

By default each peer's identity key comes from the server ("server
directory"). That protects you from a *passive* server but not from an
actively malicious one that substitutes a key. To close that gap, compare a
peer's **fingerprint** out of band and mark it verified:

```sh
umbralink peers list                       # fingerprints you should compare
umbralink peers verify -server vpn.example.com:8443 -peer alice -key umbralink-key-v1:...
umbralink peers forget -server vpn.example.com:8443 -peer alice
```

In the GUI, each client peer shows its fingerprint and state
(*unverified / verified / key changed*) in the **Services** tab, with a
**Verify** button, the first connection that includes other clients shows a
one-time explanation of the model. A verified key is **pinned**: if the peer
later advertises a different key, the change is flagged prominently and the
tunnel is refused while strict mode is on. Enable **Require verified peers**
(client `-require-verified`, or the toggle in the GUI *Settings* tab) to
refuse unverified peers entirely.

> Verification is **manual** by design (like Signal's safety numbers). There
> is no automatic trust-on-first-use. Verification decisions are stored per
> `(server, peer)` in `trust.json` in the client data directory.
