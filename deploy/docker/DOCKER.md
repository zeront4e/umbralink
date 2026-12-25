# Docker deployment

One image, two roles. The `umbralink:local` image contains the nogui binary -
a headless server **and** a console client **and** `keygen` - so the **same**
image runs either the **server** or an outbound-only **client peer**, selected
at run time by the `UMBRALINK_ROLE` environment variable (`server` is the
default). No second image is needed.

| | `UMBRALINK_ROLE=server` (default) | `UMBRALINK_ROLE=client` |
|---|---|---|
| Runs | `umbralink server` | `umbralink client -headless` |
| Compose file | `compose.yml` | `compose.client.yml` |
| First-boot seed | `configuration.yml` + web-UI password | `identity.json` (+ prints pub key / key ID) |
| Published ports | `443/udp`, `80/tcp`, `7243` (loopback) | none (outbound QUIC only) |
| `/data` holds | config, join requests, web-UI secret, ACME state | the identity key |
| Certificate | Let's Encrypt, obtained + renewed in-process (ACME) | verifies the server's cert (system trust, or `-pin`) |

Everything from the next section down through "Upgrades / rebuilds" describes
the **server** role. Jump to [Client](#client) for the peer container.

The server runs on a dynamic-DNS domain (`vpn.example.com`), with
**all** files it reads or writes in a `data/` directory next to `compose.yml`
(i.e. `deploy/docker/data/` in the repo) and a **Let's Encrypt** certificate
for the QUIC data plane, so clients rely on normal system trust - no pinning
needed.

## How the Let's Encrypt certificate works

The server obtains and renews its own certificate **in-process** (ACME,
HTTP-01, via certmagic). There is no sidecar: WebTransport is HTTP/3 over
QUIC (UDP) and stock Caddy cannot proxy it (caddyserver/caddy#5421), so a
Caddy reverse proxy was never useful - only its certificate manager was, and
that now lives inside umbralink.

| Plane | Protocol | Endpoint | Served by |
|---|---|---|---|
| Data | QUIC / TLS 1.3, **UDP 443** | `/umbralink[/<join-token>]` | umbralink, published **directly** (`443:8443/udp`) with the LE cert |
| Web UI | plain HTTP over **TCP** | `http://127.0.0.1:7243/` on the host | umbralink - **host-only, never internet-reachable** |
| ACME | HTTP, **TCP 80** | `/.well-known/acme-challenge/` | umbralink (container port 8081, mapped to host 80) |

The container runs **unprivileged**, so it cannot bind port 80 directly.
Instead the server answers ACME HTTP-01 challenges on container port **8081**
(`tls.acme-http-port`), and `compose.yml` maps host `80` to it.

The certificate assets (leaf, key, ACME account) live under
`deploy/docker/data/certmagic/`. The server issues the certificate at startup - if it
cannot (no internet, the domain not resolving to this host yet, or `80/tcp`
not reachable from the internet) it **refuses to start** and retries every
30 s. There is no self-signed fallback. Renewals happen in-process (Let's
Encrypt certs last 90 days. Renewal is attempted around day 60) and take
effect on the next handshake - no restart.

## Files

| File | Purpose |
|---|---|
| `deploy/docker/Dockerfile` | Multi-stage image: `golang:1.27` build (CGO off, `-tags nogui` - headless server + console client + keygen, no Fyne) → slim `alpine` + openssl runtime. Both base images are pinned to a point-release tag and its manifest digest. The build stage must stay at or above the Go version `go.mod` requires. Serves **both** roles. |
| `deploy/docker/compose.yml` | **Server** service; bind-mounts `./data:/data` (resolved relative to this directory). Publishes `443/udp`, `8443/udp`, host `80` → container `8081` (ACME), and the web UI on `127.0.0.1:7243` |
| `deploy/docker/compose.client.yml` | **Client** service (same image, `UMBRALINK_ROLE=client`); bind-mounts `./client-data:/data`; publishes **no** ports |
| `deploy/docker/entrypoint.sh` | Thin dispatcher: drops to a non-root UID/GID (shared by both roles), then `exec`s the role script chosen by `UMBRALINK_ROLE` (default `server`) |
| `deploy/docker/server-entrypoint.sh` | Server role: seeds the config (fresh `join-path` token, `acme-domain` from `$UMBRALINK_DOMAIN`) + web-UI password on first boot, then runs the server as a supervised child that restarts on failure (gives up after 5 consecutive exits. The compose `restart: unless-stopped` then takes over); a compose healthcheck probes the web UI port (7243) |
| `deploy/docker/client-entrypoint.sh` | Client role: seeds `identity.json` (keygen) on first boot and prints the pub key + key ID, then runs `umbralink client -headless` under a supervisor that reconnects on drop |
| `deploy/docker/seed/configuration.yml` | Server config seed copied to `deploy/docker/data/configuration.yml` on first boot |
| `.dockerignore` (repo root) | Keeps the build context clean (no `.git`, `third_party`, `dist`, local data); it must live at the build-context root, which is the repo root |

## Prerequisites

1. Docker with the Compose plugin (`docker compose`).
2. `vpn.example.com` resolves to this machine's public IP
   (dynamic DNS updating it).
3. The router forwards to the Docker host:
   * `80/tcp` - ACME HTTP-01 challenges
   * `443/udp` - **required** for the QUIC data plane (some ISPs block
     inbound UDP 443; if clients can't connect, check this first)

## Quick start

From the repo root:

```sh
docker compose -f deploy/docker/compose.yml up -d --build
docker compose -f deploy/docker/compose.yml logs -f umbralink    # wait for "starting on"
```

## What first boot creates

| Path | Content |
|---|---|
| `deploy/docker/data/configuration.yml` | Seed config with a **fresh random `join-path` token** and `acme-domain` from `$UMBRALINK_DOMAIN` (0600) |
| `deploy/docker/data/server-webui-secret.txt` | Web-UI password as a hex SHA-256 hash (the plaintext is written once to `webui-password.txt`, 0600, never to container logs) (0600) |
| `deploy/docker/data/certmagic/` | The in-process ACME state: Let's Encrypt cert + key + account (server-managed) |
| `deploy/docker/data/join-requests.json` | Pending join requests, created by the server itself |

The `deploy/docker/data/` directory is created on first container start
(gitignored, not part of the repo). The entrypoint chowns it to the target
UID/GID on every boot, so a fresh checkout needs no pre-creation.

## Security: non-root container, host-accessible data

**The container never runs the service as root.** The entrypoint starts as
root **only** to `chown -R` the data directory to the target UID/GID (default
**1000:1000**, set via `UMBRALINK_UID` / `UMBRALINK_GID`), then re-execs
itself via `su-exec` as that user. The config seeding and the server itself
run unprivileged - which is exactly why the ACME challenge port is 8081
rather than 80.

Consequences:

* **All data files are owned by your host user** (default 1000), so
  `deploy/docker/data/configuration.yml`, the web-UI secret and the ACME state are
  all directly readable/editable on the host - no `sudo`, no `docker cp`.
* If your host user is **not** 1000:
  `export UMBRALINK_UID=$(id -u) UMBRALINK_GID=$(id -g)` in the environment
  (or a `.env` file next to `compose.yml`), and chown any already-created
  directory: `chown -R $UMBRALINK_UID:$UMBRALINK_GID deploy/docker/data`. The
  container self-heals the data dir on boot (root chown).

## Web UI

* `http://127.0.0.1:7243/` on the Docker host - **loopback only**. It is not
  published on the domain and not reachable from other machines.
* The page edits `deploy/docker/data/configuration.yml` from the browser: structured tabs for
  server settings, TLS, clients and services (no YAML required), plus an
  **Advanced (YAML)** tab and the join-request approve/reject table. Changes
  that need a restart (`listen`, `tls.*`) are flagged in the UI.
* HTTP Basic auth: **any username** + the web-UI password (only the password
  is checked). The web UI **requires** the password file: without it the UI
  does not start at all. First boot generates a 64-character random password,
  stores only its hex SHA-256 in `deploy/docker/data/server-webui-secret.txt`, and writes
  the plaintext once to `deploy/docker/data/webui-password.txt` (mode `0600`) so it is
  not copied into Docker/container logs. Read it from there and delete that file after saving
  the password somewhere safe.
* The secret file holds the SHA-256 hash. A file whose content is *not* a valid 64-hex-digit hash
  matches no password (the UI stays locked). Generate one the same way with
  `umbralink server webui-secret`.
* The secret file is re-read per request - rotate it without a restart.
  Deleting it **locks** the UI (`503`) until a password is restored.
* The container binds `0.0.0.0:7243` (it must, to be reachable through the
  published port) and the entrypoint passes `-webui-allow-exposed` for that.
  That is only safe because compose publishes the port to **host loopback**
  (`127.0.0.1:7243:7243`). The server has no TLS for this page, so never
  change the publish to a public interface without putting TLS in front of
  it.

## Clients

Generate an identity, then either use the join flow or pre-register:

```sh
umbralink keygen -name alice -password secret -out alice.json
# prints: Public key: <BASE64>  +  Key ID: <12 chars>
```

**Option A - join flow (recommended):** the client dials the join endpoint
and you approve it in the web UI (a free `127.0.42.x` IP is auto-assigned):

```sh
umbralink client -host vpn.example.com -port 443 \
  -path /umbralink/<join-token> -identity alice.json -password secret
```

**Option B - pre-register:**

```sh
docker compose -f deploy/docker/compose.yml run --rm --entrypoint umbralink umbralink \
  server client add -name alice -ip 127.0.42.2 -key <BASE64-PUBLIC-KEY>

umbralink client -host vpn.example.com -port 443 \
  -identity alice.json -password secret
```

Notes:

* **No `-pin` needed** - the server presents a publicly signed Let's Encrypt
  certificate, so normal certificate verification against the system roots
  succeeds. Optional: add `-pin <FINGERPRINT>` to pin the exact leaf (see
  below). `-ca` / `-insecure` are available as usual.
* `-port 443` is required for the domain path - the client default is
  `8443` (`8443/udp` is also published, so reaching the host by IP works
  without `-port`).
* Registered clients dial the default path `/umbralink`. The join token path
  (`/umbralink/<token>`) is only where unregistered clients request a join.
* The join token is in `deploy/docker/data/configuration.yml` (`join-path:`) and in the authenticated web UI. It is not printed to container logs (the server prints it only to an interactive terminal).
* GUI clients: enter the host `vpn.example.com` and port `443`.

### Optional: pinning the certificate

```sh
# With an ACME config the startup banner shows the domain; the fingerprint
# appears in the logs after issuance: "Let's Encrypt certificate for
# <domain>: …, fingerprint=<base64>"
docker compose -f deploy/docker/compose.yml logs umbralink | grep fingerprint
# or from the leaf in the certmagic store (<issuer> is the ACME issuer key):
openssl x509 -in "deploy/docker/data/certmagic/certificates/<issuer>/vpn.example.com/vpn.example.com.crt" -outform DER \
  | openssl dgst -sha256 -binary | openssl base64 -A
```

The fingerprint changes whenever the certificate is renewed (roughly every
90 days) - pinning trades "system trust" for "must update clients on
renewal", so it is only worth it if you want to defend against a compromised
CA.

## Managing the running server

* **Edit the config:** change `deploy/docker/data/configuration.yml` (or use the web UI).
  The change is reloaded live, atomically and only if valid - an invalid
  file is rejected and the previous config stays in effect.
* **Run CLI subcommands against the live config:**

  ```sh
  docker compose -f deploy/docker/compose.yml run --rm --entrypoint umbralink umbralink server client list
  docker compose -f deploy/docker/compose.yml run --rm --entrypoint umbralink umbralink server client remove -name alice
  ```

## Client

The **same image** runs a headless client peer with `UMBRALINK_ROLE=client`
(set in `compose.client.yml`). A client container is **outbound-only**: it dials
the server over QUIC/UDP and **publishes no ports**. At once it

* **reaches** services exposed by the server and by other clients, and
* **exposes** its own local services to them (via `UMBRALINK_SERVICES`), so
  other peers can dial *it*.

The client entrypoint (`client-entrypoint.sh`) seeds the identity on first boot,
then runs `umbralink client -headless` under a supervisor that **reconnects**
when the session drops.

### The networking model (read this first)

A client's exposed service is reached **through the client's loopback peer IP**
(e.g. `127.0.42.2:9001`), *not* by a port on the client container. The umbralink
client process relays peer traffic to `127.0.0.1:<port>` **inside its own
network namespace** - the container's. So the process you want to tunnel must be
listening there. Three ways to arrange that:

* **Co-locate** the service in the same container (e.g. `FROM umbralink:local`
  and run the app then the client, or a single entrypoint that starts both).
* **Share a network namespace** with a sibling app container:
  `network_mode: "service:app"` on the umbralink-client service (Compose v2.7+).
* **Host networking** for a host-local service: `network_mode: host` (the client
  then reaches the service on the host's `127.0.0.1:<port>`).

Peers reach the tunneled service from **their** side: on the server host, or in
another client container, dial the client's assigned peer IP + port
(`curl http://127.0.42.2:9001/`). That peer IP comes from the server config
(`local-ip`) or is auto-assigned when a join request is approved.

### Quick start

From the repo root (builds the same image as the server):

```sh
export UMBRALINK_PASSWORD='s3cret'                 # identity passphrase (env only)
export UMBRALINK_CLIENT_NAME=webbox
export UMBRALINK_SERVER_HOST=vpn.example.com   # UMBRALINK_SERVER_PORT defaults to 443
# export UMBRALINK_SERVICES=web:9001/tcp             # optional: expose a local service

docker compose -f deploy/docker/compose.client.yml up -d --build
docker compose -f deploy/docker/compose.client.yml logs -f umbralink-client    # wait for "connected and authenticated."
```

### First boot: identity + registration

First start generates `deploy/docker/client-data/identity.json` (the client's
composite Ed25519 + ML-DSA-65 identity, encrypted with `UMBRALINK_PASSWORD`)
and prints to the logs:

```
Public key:      <BASE64>
Key ID:          <12 chars>
```

Admit the client one of two ways (the same two flows as the bare binary - see the
server section's "Clients"):

* **Pre-register:** add the client to the server config with the printed public
  key, then leave `UMBRALINK_PATH` unset (the client dials the default
  `/umbralink`):

  ```sh
  docker compose -f deploy/docker/compose.yml run --rm --entrypoint umbralink umbralink \
    server client add -name webbox -ip 127.0.42.2 -key <BASE64>
  ```

* **Join flow:** set `UMBRALINK_PATH=/umbralink/<join-token>` (the token is in
  the server's `configuration.yml` and the startup logs). The client's first
  connect records a join request. Approve it in the web UI. While pending, the
  client keeps retrying (the same identity just refreshes the request - it does
  not consume the server's new-key rate budget) and connects on the cycle after
  you approve it.

If you mount a ready-made `identity.json` into `client-data/`, first boot skips
`keygen` and just unlocks it with `UMBRALINK_PASSWORD`.

### Configuration

| Env var | Required | Default | Meaning |
|---|---|---|---|
| `UMBRALINK_ROLE` | - | `server` | set to `client` for this role |
| `UMBRALINK_SERVER_HOST` | **yes** | - | server name or IP |
| `UMBRALINK_PASSWORD` | **yes** | - | identity passphrase (env only - never on disk or the command line) |
| `UMBRALINK_CLIENT_NAME` | to keygen | - | client name, used only to create a fresh identity |
| `UMBRALINK_SERVER_PORT` | no | `443` | `8443` when reaching the host by IP |
| `UMBRALINK_PATH` | no | `/umbralink` | `/umbralink/<join-token>` for the join flow |
| `UMBRALINK_SERVICES` | no | - | services to expose, e.g. `web:9001/tcp,80/tcp` |
| `UMBRALINK_SERVICE_ADDR` | no | `127.0.0.1` | where this client's own services are reached locally (IP or hostname) |
| `UMBRALINK_PIN` | no | - | base64 SHA-256 leaf pin |
| `UMBRALINK_CA` | no | - | PEM CA file path to verify the server against |
| `UMBRALINK_INSECURE` | no | - | `1` to skip verification (development only) |
| `UMBRALINK_SERVER_NAME` | no | - | TLS SNI override (dialling by IP) |
| `UMBRALINK_EXIT_AFTER` | no | - | pass through to the client |

With a Let's Encrypt server there is **no `-pin` needed** - the client verifies
the server's publicly signed certificate against the system roots (the image
ships `ca-certificates`). Add `UMBRALINK_PIN` only to defend against a
compromised CA.

### Exposing services + access control

`UMBRALINK_SERVICES` announces this client's own services. By default an
announced/own service is **owner-only** - other peers cannot reach it until the
admin grants access. In the server's `configuration.yml` (or the web UI),
declare the service with `owner: <this client>` and an `access` list:

```yaml
services:
    - name: web
      owner: webbox
      ports:
        - port: 9001
          protocol: tcp
      access: [client-a, client-b]   # empty/missing = owner-only; use all to expose
```

A UDP-only service can't be reachability-probed (it reports no status). TCP is
checked by the service owner.

### Auto-reconnect

The headless client exits when its session closes. The entrypoint relaunches it
with a short backoff, so a transient network drop or a server restart
re-establishes the tunnel automatically. A clean exit (status 0, e.g.
`-exit-after` elapsed) stops the supervisor.

### Reaching the client's service

From the server host or another client container:

```sh
curl http://127.0.42.2:9001/     # the client's peer IP + the exposed port
```

Success: `curl` exit code 0 and the expected body.

### Client troubleshooting

* **`UMBRALINK_PASSWORD is required`** → set it in the environment or a `.env`
  file next to `compose.client.yml`. It's the passphrase the identity is created
  / unlocked with.
* **`unlock identity: …`** → `UMBRALINK_PASSWORD` doesn't match
  `client-data/identity.json` (wrong passphrase, or a `identity.json` made with
  a different one).
* **`UMBRALINK_CLIENT_NAME is required …`** → no `identity.json` yet and no name
  given to create one: set `UMBRALINK_CLIENT_NAME` or mount a ready-made
  `identity.json`.
* **keeps printing "awaiting admin approval"** → the client isn't admitted yet:
  pre-register it (`server client add …`) or approve its join request in the web
  UI (match the Key ID printed at first boot).
* **connected, but a service is unreachable** → the local process isn't
  listening on `127.0.0.1:<port>` in the client container's netns (see the
  networking model), or the server config hasn't granted `access` to the dialing
  peer.

## Persistence

| State | Where | Survives |
|---|---|---|
| umbralink config, join requests, web-UI secret, ACME state (server) | `deploy/docker/data/` (bind mount) | `docker compose down`, image rebuilds, host reboots (remove the directory manually to reset) |
| umbralink identity key (client) | `deploy/docker/client-data/` (bind mount) | same - remove the directory to force a fresh keygen (which mints a *new* key that must be re-admitted) |

## Ports

| Host port | Proto | Purpose |
|---|---|---|
| 80 | tcp | ACME HTTP-01 challenges (→ container 8081) |
| 443 | udp | QUIC/WebTransport data plane |
| 8443 | udp | Client default port (direct access) |
| 127.0.0.1:7243 | tcp | Web UI (loopback only) |

These are the **server-role** ports. The **client** role publishes none - it is
outbound-only.

## Renewal behaviour

The in-process certificate manager renews the Let's Encrypt certificate
automatically (about 60 days after issuance) and stores the new pair in
`deploy/docker/data/certmagic/`. The server serves the renewed certificate on the next
handshake - no restart, no disconnect. If a renewal attempt fails
transiently it is retried on the usual maintenance interval.

## Upgrades / rebuilds

```sh
git pull
docker compose -f deploy/docker/compose.yml build && docker compose -f deploy/docker/compose.yml up -d
```

`deploy/docker/data/` persists, so the config, client registrations, join requests and
web-UI password are unchanged. Clients keep working across the bump - the
certificate (and thus system trust) is unaffected unless `deploy/docker/data/certmagic`
was also reset.

Optional environment variables: `UMBRALINK_ROLE` (`server` (default) or
`client` - selects the role; see the [Client](#client) configuration table for
the client-specific vars), `UMBRALINK_UID` / `UMBRALINK_GID` (default
`1000`), `UMBRALINK_DATA_DIR` (default `/data`), `UMBRALINK_DOMAIN` (domain
the in-process ACME manages. Default `vpn.example.com`),
`UMBRALINK_WEBUI_LISTEN` (default `0.0.0.0:7243`), `UMBRALINK_WEBUI_ALLOW_EXPOSED`
(default `1`; set `0` to make the server refuse the non-loopback web UI bind
- the server then keeps running **without** the web UI, which is logged and
leaves the published 7243 port dead. To get a UI at all you must also point
`UMBRALINK_WEBUI_LISTEN` at loopback and change the port publish
accordingly). Compose:
`UMBRALINK_VERSION` (image build version, default `dev`).

## Troubleshooting

* **umbralink logs "certificate issuance for … failed … (retrying in 30s)"
  repeatedly** → the ACME challenge cannot be reached: the domain must
  publicly resolve to the host (dynamic DNS) and `80/tcp` must be forwarded
  to it. Check from the internet: `curl -v http://vpn.example.com/.well-known/acme-challenge/`.
  Note the challenge listener is **ephemeral**: the server only listens on the
  challenge port while a challenge is in flight, so a `connection refused` in
  steady state is normal - the check is only meaningful in the middle of a
  retry (it should then return `404` for a random path, proving port 80
  reaches the container). The container keeps retrying, so fixing
  DNS/forwards is enough.
* **Clients can't connect but the web UI works** → UDP 443 is not reaching
  the host (router forward missing, or the ISP blocks inbound UDP 443).
* **Web UI 401** → the username may be anything. Only the password is
  checked. The password is the one printed at first boot (the file
  `deploy/docker/data/server-webui-secret.txt` holds only its SHA-256 hash).
* **Cert renewal disconnect** → none: renewals are picked up in-process on
  the next handshake.
* **umbralink exits immediately / "permission denied" writing to `/data`** →
  the host data directory is not owned by the container user:
  `chown -R ${UMBRALINK_UID:-1000}:${UMBRALINK_GID:-1000} deploy/docker/data`.
* **Resetting the ACME account** → stop the container and delete
  `deploy/docker/data/certmagic` (note: Let's Encrypt rate-limits failed orders per
  domain).
