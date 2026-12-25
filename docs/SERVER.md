# Server

Details for running and configuring the headless server. The quick start in
the main [README](../README.md) gets you from zero to a connected client;
this page is the reference.

## Commands

| Command | Purpose |
|---------|---------|
| `umbralink server [flags]` | Run the headless server |
| `umbralink server init [flags]` | Create a starter `configuration.yml` (with a join-path token) |
| `umbralink server webui-secret [flags]` | Generate a 64‑char random web UI password, print it once, and store its SHA‑256 hash in the secret file |
| `umbralink server client add [flags]` | Add a client to the config |
| `umbralink server client remove [flags]` | Remove a client (and its services) |
| `umbralink server client list [flags]` | List configured clients |
| `umbralink keygen [flags]` | Generate a client identity (prints the public key token, fingerprint, and 12-char key ID) |
| `umbralink peers list\|verify\|forget` | Manage the local peer‑verification trust store without connecting (fingerprints to compare, key pinning) |
| `umbralink version` | Print version information |

| Flag | Meaning |
|------|---------|
| `-config` | Path to the config file (default `configuration.yml`) |
| `-listen` (init) | Listen address for the starter config (default `0.0.0.0:8443`) |
| `-name` / `-ip` / `-key` (add) | Required: client name, loopback IP, hybrid public‑key token (`umbralink-key-v1:…`, as printed by `keygen`) |
| `-desc` (add) | Optional description |
| `-created` (add) | Optional RFC3339 key creation time (default now) |
| `-webui` | Web UI listen address (default `127.0.0.1:7243`), `"off"` disables it |
| `-webui-allow-exposed` | Allow a non-loopback web UI bind (plain HTTP, only behind a host-loopback port publish or firewall) |
| `-file` (webui-secret) | Target secret file (default `server-webui-secret.txt` in the working directory), prompts to confirm overwriting an existing file |

## TLS & certificate

* Set `server.tls.self-signed: true` (or leave `cert`/`key` empty) to **auto‑generate** a self‑signed cert (default validity 24h). The server prints its **certificate fingerprint** at startup.
* Provide your own with `server.tls.cert` / `server.tls.key`.
* Or obtain and renew a **Let's Encrypt** certificate in-process (ACME, HTTP‑01) with `server.tls.acme-domain` (mutually exclusive with the other options). The server issues the cert at startup - refusing to start if it cannot - and renews it automatically. The challenge is answered on `acme-http-port` (default `80`), use an unprivileged port (e.g. `8081`) in containers. See the [Docker deployment](../README.md#docker).

## Client authentication

* Each client is identified by a unique **hybrid Ed25519 + ML‑DSA‑65 public key** in the config. A client that cannot authenticate is **dropped immediately**.
* The identity is **composite**: every signature is valid only if *both* halves verify, so a future quantum adversary cannot forge it by breaking Ed25519, and a classical adversary cannot forge it by breaking ML‑DSA. The server's generated self‑signed certificate is ML‑DSA‑65, and the TLS key exchange **requires** a hybrid post-quantum group (`X25519MLKEM768` or another hybrid group). A classical-only negotiation is refused.
* The authentication signature is bound to the TLS connection (channel binding, auth payload v3, WebTransport ALPN `umbralink/4`), so a malicious server cannot relay a client's signature to another server where the same client key is registered.
* Client‑to‑client tunnels are **end‑to‑end encrypted** (see [End-to-end encryption](security/end-to-end-encryption.md)). The server sees only ciphertext and the plaintext routing header.
* Keys expire after `server.key-expiry` (default `90d`) measured from the registration time the **server recorded** (`created-at`, set when the client is added or its join request approved), never from a timestamp the client claims - a stolen key cannot extend its own life. `created-at` is required: entries without it are rejected by validation and authentication (re-add the client to stamp it).
* `server.auth-timeout` (default `10s`) bounds how long the server waits for the client's auth message.
* Devices with a **validly signed but unregistered** key are not dropped silently: they are recorded as a **join request** for admin approval (next section).
* Join requests are recorded **only** on the configured **secret join path** (`join-path`, 16–24 chars). The default path `/umbralink` serves registered clients only. An empty `join-path` **disables join requests entirely** (registered clients still connect. Add clients manually or configure a token).
* **The endpoint is silent to probes.** Requests that carry no pre‑authentication data get **no reply at all** - the connection is dropped: unknown paths (instead of the old 404), plain HTTP/3 requests such as `curl` on any path (instead of the old 400), and unauthenticated auth failures on the default path (the session closes without a protocol error, regardless of whether the claimed name is registered). Detailed auth diagnostics are sent only after the requester has proven possession of the registered client's private key, or on the token-protected join path (which must answer “awaiting admin approval”). The TLS handshake and certificate remain visible, of course - that is the endpoint itself.

## Join requests (onboarding)

Instead of pasting public keys into the config by hand, let a device request a join:

1. `server init` generates a **join-path token** and prints the endpoint, e.g.
   `https://203.0.113.10:8443/umbralink/<token>` - the real token is unique per
   server and only printed there (also shown in the web UI, with a copy
   button).
2. On the device: `umbralink keygen -name alice -password secret` - this prints
   the public key and a short **key ID**.
3. Connect with the non‑public path:
   `umbralink client -host 203.0.113.10 -path /umbralink/<token> -insecure -password secret`
4. The client reports the key ID: the console client prints it and exits
   (*"awaiting admin approval: key-id …"*), and the GUI client shows it in the
   status bar and the Identity tab.
5. In the **web UI** the request appears in the pending join table (name, key
   ID, public key, first/last seen, source). **Allow** registers the client -
   the claimed name and key are kept, and the next free IP of `server.subnet` (first address not already taken)
   is assigned to it, **Reject** discards the request.
6. Re-run the client and it connects. Registered clients may use the join
   path or the default path, the token is obscurity, the real gate is the
   signature + your approval + the out‑of‑band key ID.

Pending requests persist in `join-requests.json` next to the config file and
are pruned after `server.join-request-expiry` (default `30d`). The file write
is debounced (1 s), and each source IP can record at most 64 *new* keys per
minute, so a flood of join attempts cannot enumerate keys or drive disk
writes.

## Runtime reload

The server watches the config file and **reloads atomically**: the new file is parsed and fully validated first, and only then swapped in. If it is invalid, the **previous config stays in effect**. This is how you add/remove clients or services without restarting.

## Web UI

The server ships a small management page for configuring the running server
without leaving the terminal:

* Default address: **http://127.0.0.1:7243/** (change with
  `umbralink server -webui 127.0.0.1:9000`, disable with `-webui off`).
* **Structured editor.** Tabs edit every option in `configuration.yml` without
  touching YAML: *Server settings* (`name`, `listen`, `subnet`, `local-ip`,
  `key-expiry`, `auth-timeout`, `max-sessions`, `max-sessions-per-ip`,
  `service-probe-interval`, `join-path`, `join-request-expiry`), *TLS* (self-signed / cert+key / Let's Encrypt ACME),
  *Clients* (add/edit/remove, the local IP can be auto-assigned), and
  *Services* (owner, ports, access, listen address, icon, HTTP service, optional notification sound).
  **Validation runs
  live as you type** (the page checks the document against the server without
  saving and clears the error once it is fixed), **Save** then applies it
  atomically - the same reload path the file watcher uses. An invalid change
  is rejected with a `422` and the old config stays in effect.
* **Restart-required changes** (`server.listen` and everything under
  `server.tls`) are saved but only take effect after a server restart, the UI
  marks those fields and warns after saving.
* **Join endpoint & token.** The page shows the join endpoint with a copy
  button and can **regenerate the join-path token** in one click (existing
  join links stop working).
* The page also shows a live table of connected peers and their exposed
  services, and a **pending join requests** table (approve/reject). A badge in
  the header (visible on every tab) counts pending requests and pulses until
  you open the *Join requests* tab.
* **Advanced (YAML)** tab keeps the raw `configuration.yml` editor for full
  control, **Save** there validates the YAML (server rejects invalid configs
  with a `422` and keeps the old file) and applies it atomically.
* **Authentication is mandatory.** The web UI only starts when a password
  file exists, without one it does not listen at all (the server logs how to
  create it). Run `umbralink server webui-secret` to generate a 64‑character
  random password (printed once to the console) and store its SHA‑256 hash in
  `server-webui-secret.txt` - the plaintext password never lives on disk.
  The secret file must be a regular, non-symlink file with mode `0600`
  (generated files are). Use the generated high-entropy password rather than
  a human-chosen one, since the verifier is a fast SHA-256 hash.
  `umbralink server init` creates one automatically for a fresh install.
  Closing the page then requires HTTP basic auth (any username). Deleting or
  emptying the file **locks the UI** (`503`) until a password is restored.
  Rotation takes effect on the next request, no restart needed.
* **Loopback‑only.** The UI speaks plain HTTP, so it refuses to bind a
  non‑loopback address: the password would otherwise cross the network in
  cleartext. To reach it from another machine, forward the port over SSH
  (`ssh -L 7243:127.0.0.1:7243 host`) and browse
  `http://127.0.0.1:7243/`. Container deployments whose published port is
  itself bound to host loopback can opt in explicitly with
  `-webui-allow-exposed` (the server logs a warning).
* **DNS‑rebinding / CSRF hardening.** Requests whose `Host` header is not a
  loopback name are refused (`421`), as are requests carrying a non‑loopback
  `Origin` (`403`).
* **Brute‑force protection.** Failed logins are rate‑limited per client
  address (10 failures per 5 minutes ⇒ `429` with `Retry-After`), valid
  credentials always pass and reset the counter.
* **CSRF protection.** Mutating requests (`POST /api/...`) must carry the
  `X-Umbralink-CSRF: umbralink` header, which cross‑origin pages cannot set,
  so a hostile page the admin visits cannot approve joins or rewrite the
  config.

## `configuration.yml` reference

A fully commented example covering every option is in
[`docs/configuration.example.yml`](configuration.example.yml) - copy it, paste in
your `keygen` public keys, and run the server.

```yaml
server:
  name: server            # how clients address the server (default "server")
  listen: 0.0.0.0:8443    # host:port (default 127.0.0.1:8443)
  subnet: 127.0.42.0/24   # CIDR in 127.0.0.0/8 (max /30) for all peer IPs (default 127.0.42.0/24)
  local-ip: 127.0.42.1    # loopback IP the server maps to on clients (default: first usable address of subnet)
  key-expiry: 90d         # max age of a client key (default 90d)
  auth-timeout: 10s       # default 10s
  max-sessions: 512       # max concurrent client sessions (default 512)
  max-sessions-per-ip: 32 # max concurrent sessions from one source IP (default 32)
  service-probe-interval: 5s  # how often the server checks its own services (default 5s)
  join-path: ""                # 16-24 char token for the non-public join endpoint; empty disables join requests
  join-request-expiry: 30d  # how long a pending join request stays recorded (default 30d)
  tls:
    self-signed: true     # auto-generate a self-signed cert
    validity: 24h         # lifetime of the generated cert (default 24h)
    # cert: /path/cert.pem
    # key:  /path/key.pem
    # dns-names: [vpn.example.com]
    # ip-addresses: [192.168.1.10]
    # Let's Encrypt, managed in-process (instead of the above):
    # acme-domain: vpn.example.com   # issued at startup, server refuses to start if it fails
    # acme-email: admin@example.com  # ACME account contact (expiration notices)
    # acme-http-port: 80             # port for the ACME HTTP-01 challenge (default 80)

clients:
  - name: a
    description: "Alice's laptop"
    local-ip: 127.0.42.2
    public-key: umbralink-key-v1:ed25519+ml-dsa-65:<base64>
    created-at: 2026-01-01T00:00:00Z
  - name: b
    local-ip: 127.0.42.3
    public-key: umbralink-key-v1:ed25519+ml-dsa-65:<base64>

services:
  - name: web
    owner: server               # "server" or a client name
    description: "Server-hosted web app"
    # icon: <BASE64 PNG>        # optional icon shown in the GUI
    # sound: <BASE64 AUDIO>     # optional WAV/OGG/MP3 sound for service notifications
    # http: true                # optional: marks an HTTP service, adding a
                                # browser button/link that opens it at
                                # http://<owner loopback ip>:<first tcp port>/
    ports:
      - { port: 80, protocol: tcp }
    access: all                 # "all" (or "any"/"*") or a list of client names; omitted/empty = owner-only
    # listen-address: 127.0.0.1  # where the owner listens locally (default 127.0.0.1)
  - name: app
    owner: a
    ports:
      - { port: 9000, protocol: tcp }
      - { port: 53, protocol: udp }
    access: [b]                 # only client b may reach a's app
```

Durations accept `90d`, `7w`, `24h`, `30m`, or bare seconds (`300`).
