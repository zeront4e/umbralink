<img src="./umbralink.png" alt="umbralink logo" width="400px">
<br>

# umbralink

A small, cross‑platform tunnel built on **WebTransport** (HTTP/3 over QUIC with TLS 1.3). An alternative to VPNs and mesh-solutions (like ZeroTier or Hamachi) to connect devices with each other. No root-access, no services, no subscriptions and everything is open source.

# Features

* 🌐 **One cross‑platform binary** - headless server or GUI-/console-client (Windows and Linux), Android-client, Docker server image
* 🛰️ **WebTransport** (HTTP/3 with QUIC with TLS 1.3) - all TCP *and* UDP flows over a single tunnel
* 🏠 **Loopback addressing** - reach any peer's service by dialing its `127.0.42.x:port` on your own machine
* 🔐 **Hybrid post‑quantum identities** (Ed25519 + ML‑DSA‑65) - a signature is valid only if *both* halves verify
* 🛡️ **End‑to‑end encryption** between clients - the relay server sees only ciphertext, with no plaintext fallback (fails closed)
* 🤝 **Manual peer verification** - out‑of‑band fingerprint compare, key pinning and strict mode (no trust‑on‑first‑use)
* 👋 **Join‑request onboarding** - a new device connects via a secret path, shows a key ID, an admin approves it in the web UI
* 🖥️ **Admin web UI** - live‑validated config editor, logs, join approval, auth mandatory, loopback‑only
* 🔌 **Local HTTP API** - optional, token‑protected POST actions for host software with Swagger UI, configurable from the client settings or server web UI ([details](docs/HTTP-API.md))
* 🔄 **Hot config reload** - atomic and validated, add/remove clients or services without restarts
* 📜 **Flexible TLS** - self‑signed, own cert/key, or in‑process Let's Encrypt (ACME-client) with auto‑renewal
* 📱 **Android first‑class** - APK, QR‑code import (camera/file/paste), wake‑lock and foreground‑service keep‑alive, automatic reconnect after network drops, and a configurable idle cutoff that releases the connection to save power
* 🚦 **Access control & status** - per‑service access lists, reachability probes, service icons
* 🧩 **Native service shortcuts** - launch a service URL (or custom app scheme) from the Linux/Windows menu or an Android home‑screen shortcut. Umbralink checks access first and connects when needed

# How it works

A headless **server** (with an optional configuration web-ui) and one or more **clients**. Each peer gets a unique **loopback IP** from a configurable subnet (`server.subnet`, default `127.0.42.0/24`, inside `127.0.0.0/8`). A client can then reach another peer's (or the server's) local services by simply dialing that peer's loopback IP + port on its own machine.

```
            internet / LAN
      +------------------------------------------------+
      |  server (Z) with 127.0.42.1 as internal ip     |
      |  exposes web app on 127.0.42.1:80              |
      |  and binds to public ip (e.g. 203.0.113.10)    |
      +-------\-------------------------------/--------+
               \                             /
      WebTransport to 203.0.113.10     WebTransport to 203.0.113.10
               /                                  \
            client A                            client B
      internal ip: 127.0.42.2             internal ip: 127.0.42.3
```

* To reach **server Z's** web app from client A: `curl http://127.0.42.1:80/` (A's local listener at the server's peer IP)
* To reach **client A's** app (running on A at A's own `127.0.0.1:9000`) from client B: `curl http://127.0.42.2:9000/` (B's local listener at A's peer IP)

Every connection is authenticated per‑client with a **hybrid post‑quantum identity** (Ed25519 + ML‑DSA‑65), and client‑to‑client traffic is **end‑to‑end encrypted** so the relay server cannot read it ([details](docs/security/SECURITY.md)). The transport itself uses hybrid post‑quantum key exchange. Which services each client may reach lives in a single `configuration.yml` that the server reloads at runtime.

## IP scheme with example

| Peer | Loopback IP (default) | How it's set |
|------|----------------------|--------------|
| Server | `127.0.42.1` | `server.local-ip` (or the first usable address of `server.subnet`) |
| Client `a` | `127.0.42.2` | the client's `local-ip` in the config |
| Client `b` | `127.0.42.3` | the client's `local-ip` in the config |

All IPs **must** be inside `server.subnet` (default `127.0.42.0/24`, itself
required to be inside `127.0.0.0/8` and at most `/30`) and unique. The subnet
controls both the server's derived IP and the auto‑assignment range for new
clients (web UI approve walks the subnet from its first usable address).
A peer can always reach its own services. Any `127.x.x.x:port` that a peer is
*not* allowed to reach is simply not bound locally.

# Requirements

* **Go 1.27+** to build from source (run `./build/setup.sh`, which downloads a project-local copy into `./third_party/.go` when no suitable system Go is found).
* The default binary includes the Fyne **GUI** client, which needs **CGO + OpenGL/X11**. Build it on the target machine, or provide a C cross toolchain.
* The **headless** binary (`-tags nogui`) is pure Go (CGO off, builds for any target).
* Targets: Windows, Linux, Android. Native extras like a camera QR scan are Android‑only and degrade gracefully elsewhere.

# Install

## One line (Linux client)

Copy and paste this into a terminal:

```sh
curl -fsSL https://raw.githubusercontent.com/zeront4e/umbralink/main/deploy/client/setup.sh -o umbralink-setup.sh && bash umbralink-setup.sh
```

The script (no root, no Go - everything stays under your `$HOME`) then:

* checks whether umbralink is already installed at `~/.local/bin/umbralink` and whether a newer version exists on GitHub, and asks before downloading the release's pure‑Go **headless** asset for your architecture (`umbralink-linux-<arch>-headless`. The plain amd64 asset is the GUI build and needs the OpenGL/X11 runtime libraries a headless client box does not have) - verifying the SHA‑256 against the release's `CHECKSUMS.txt` before the old binary is replaced,
* asks whether to set it up as a systemd **user** service (`umbralink.service`) that starts the headless client at boot (enabling lingering; if that needs root, it prints the exact command),
* creates the client identity (`umbralink keygen`, encrypted with the passphrase you choose) when there is none yet - printing the public key and the 12‑char key ID you use to register the client on the server,
* asks whether to store that passphrase at `~/.config/umbralink/service.env` (mode `0600`, loaded by the unit via `EnvironmentFile=`) - **only with your explicit consent**, since without it autostart is impossible. The unit file itself contains no secret.

After the run, **all of the user's umbralink data lives in one place** - `~/.config/umbralink/`: the script installs itself there as `setup.sh`, and the identity, the passphrase file, settings and the log are in the same directory. The only files outside it are the binary (`~/.local/bin/umbralink`) and the systemd unit file (which must live at `~/.config/systemd/user/`, where the user manager looks - there is no way to point it elsewhere). Re‑running `~/.config/umbralink/setup.sh` is the update path (newer release → prompt → verified download → service restart only if something actually changed).

The same setup works unattended, with the environment variables instead of prompts (same names as the Docker client role. `UMBRALINK_PIN` is the fingerprint printed by `umbralink server` for self‑signed servers):

```sh
curl -fsSL https://raw.githubusercontent.com/zeront4e/umbralink/main/deploy/client/setup.sh -o umbralink-setup.sh \
  && UMBRALINK_SERVER_HOST=vpn.example.com \
     UMBRALINK_CLIENT_NAME=laptop \
     UMBRALINK_PASSWORD='the identity passphrase' \
     UMBRALINK_PIN='<server cert fingerprint>' \
     bash umbralink-setup.sh -y
```

Requirements: Linux, `bash`, `curl` (or `wget`), and - for the service part - a running systemd user session.

## From source

One-time setup (optional): `./build/setup.sh` makes the checkout self-sufficient - it detects what is already installed and, with your confirmation, downloads anything missing into `./third_party` (a project-local Go if none is usable, plus the Android toolchains below). It never installs anything on the host system.

```sh
./build/build.sh                 # amd64 with GUI + AppImage + headless twin, arm64 headless
./build/build.sh --no-gui        # only the pure-Go headless binaries (no Fyne GUI)
./build/build.sh --no-appimage   # bare binaries, no AppImage
./build/build.sh --gui-arch both # build the GUI for every arch (needs the cross C toolchain + GL/X11 libs)
./build/build.sh --arch amd64    # only one arch (amd64|arm64|both)
./build/build.sh --version 1.2.3 # bake a specific version string into the binary
```

Artifacts land in `./dist`:

* `umbralink-<os>-<arch>` -> unified binary (headless server + console client + Fyne GUI)
* `umbralink-<os>-<arch>-headless` -> the pure‑Go headless twin of an arch that also got the GUI build (what `deploy/client/setup.sh` installs for the systemd client service - the GUI binary cannot run on a machine without the OpenGL/X11 runtime libraries)
* `umbralink-<version>-<abi>.AppImage` -> portable GUI launcher (GUI builds): a real AppImageType 2 image with the `.desktop` entry and the icon embedded - no absolute paths, fully relocatable. `appimagetool` is downloaded into `./third_party` on first use. Like the bare GUI binary it still needs the system's OpenGL/X11 runtime libraries.

By default only amd64 is built with the GUI (it needs CGO + the target's OpenGL/X11 libraries), arm64 is the pure-Go headless build. `--gui-arch amd64|arm64|both|none` controls which archs attempt the GUI build, and any target whose GUI build cannot be made (no C compiler, missing GL/X11 libs) falls back to headless automatically.

You can also build directly:

```sh
go build -o umbralink ./cmd/umbralink             # unified binary (GUI needs CGO + OpenGL/X11 dev libs)
go build -tags nogui -o umbralink ./cmd/umbralink # headless only (pure Go, cross-compiles)
```

## Docker

The published image (**`ghcr.io/zeront4e/umbralink`**, one image, two roles) runs the server on a dynamic-DNS domain with a single compose file - the QUIC data plane is published on `443/udp` with a **Let's Encrypt certificate the server obtains and renews in-process** (no sidecar), the web UI stays host-only, and state lives in `deploy/docker/data/`:

```sh
docker compose -f deploy/docker/compose.yml up -d --build
```

The same image also runs an outbound-only **client peer** (`deploy/docker/compose.client.yml`, `UMBRALINK_ROLE=client`): it dials the server over QUIC/UDP, publishes no ports, and auto-reconnects. See **`deploy/docker/DOCKER.md`** for the full guide (router forwards, the client's networking model, `UMBRALINK_*` configuration). Without Docker: the [one-line Linux client install](#one-line-linux-client) above, and a systemd-based homeserver install in **`deploy/homeserver/`**.

## Android (APK)

An installable **arm64-v8a** APK of the GUI client is built with the Fyne CLI (should work on Android devices from ~2018 or newer). Every toolchain dependency is downloaded into `./third_party` - nothing is installed on the host system:

```sh
./build/setup-android.sh     # one-time: fetch the toolchains into ./third_party
./build/setup-signing-key.sh # one-time: create the release signing key in ./android-signing
./build/build-android.sh     # -> dist/umbralink.apk (arm64-v8a), release-signed
```

The APK is signed with the release signing key in `./android-signing/`
(gitignored, keep it backed up and never commit it) - pass `--key FILE
--cert FILE` to use another key, or `--debug` for a throwaway local build
signed with the public Fyne debug certificate. Copy the APK to the device (or
`adb install dist/umbralink.apk`) and install it. Easier: the [F-Droid
repository below](#f-droid-custom-repository) serves the same release-signed
build, with updates.

## F-Droid (custom repository)

Android builds are published to this project's own F-Droid repository, so
installs and updates go through F-Droid:

1. Install [F-Droid](https://f-droid.org) (Droid-ify and Neo Store accept the
   same repository).
2. In F-Droid open **Settings → Repositories → Add repository (+)** and enter
   `https://zeront4e.github.io/umbralink` - the client appends `/fdroid/repo`
   automatically, so the repository files are fetched from
   `https://zeront4e.github.io/umbralink/fdroid/repo`.
3. Confirm that the repository signing certificate fingerprint matches:

   ```
   SHA-256: d2ead28bae0d40d19be6609fc08af75512eb60e7cd9961224eddf138e33baff2
   ```

4. Go back, pull to refresh the repository, search for **umbralink** and
   install. New stable releases show up as F-Droid updates.

While a session is connected, the app holds a wake lock and a foreground
service (Android) and reconnects automatically after network drops, it
**stops when the tunnel is idle** (default 10 minutes) to save battery. All
of this is configurable under **Settings → Connection** - see
[docs/CLIENT.md](docs/CLIENT.md).

# Quick start (end to end)

```sh
# In the repo (or with a release binary), one command per role:
./build/build.sh
P=./dist/umbralink-linux-amd64

# 1. Create a starter configuration.yml
$P server init

# 2. Generate a client identity (prints the public key token, fingerprint, key ID)
$P keygen -name a -password secret
#    -> Public key: umbralink-key-v1:ed25519+ml-dsa-65:<base64>

# 3. Register that client on the server (assign its loopback IP).
#    (Or skip this: connect via the join endpoint and approve the request
#    in the web UI - see "Join requests" in docs/SERVER.md.)
$P server client add -name a -ip 127.0.42.2 -key umbralink-key-v1:ed25519+ml-dsa-65:<base64>

# 4. Run the server (terminal 1). Prints the cert fingerprint.
$P server -config configuration.yml

# 5. Run a client (terminal 2). -headless runs the console client (without it,
#    the Fyne GUI opens and auto-connects). -insecure skips cert verification (dev only).
#    (Dial the address the server listens on - 127.0.0.1 works for the init
#    config, which listens on 0.0.0.0:8443. 127.0.42.1 is NOT the server's
#    address: it is the peer IP at which clients reach the server's services.)
$P client -headless -host 127.0.0.1 -insecure -password secret
```

The client now binds local listeners for every service it is allowed to reach. Point any tool at the peer's loopback IP:

```sh
curl http://127.0.42.1:80/      # -> server's local web app
```

To verify the whole data path automatically (server‑owned service,
client‑to‑client service, and the join flow), run the local end‑to‑end
scenario: `./test/local/test.sh` - see `test/local/README.md`.

# Server

| Command | Purpose |
|---------|---------|
| `umbralink server [flags]` | Run the headless server |
| `umbralink server init [flags]` | Create a starter `configuration.yml` (with a join-path token) |
| `umbralink server webui-secret [flags]` | Generate a web UI password, store its SHA‑256 hash |
| `umbralink server client add\|remove\|list [flags]` | Manage clients in the config |
| `umbralink keygen [flags]` | Generate a client identity |
| `umbralink peers list\|verify\|forget` | Manage the peer‑verification trust store |

The server offers three TLS modes (self‑signed / own cert / in‑process
Let's Encrypt), drops any client that cannot authenticate with its hybrid
key, records unknown-but-valid keys as **join requests** for web-UI approval,
and watches `configuration.yml` for atomic, validated **hot reloads**. The
admin **web UI** (`http://127.0.0.1:7243/`, basic auth mandatory, loopback‑only)
edits the whole config with live validation, shows live peer/service status,
and approves join requests.

Full reference - flags, TLS details, client authentication, join requests,
web UI, and the `configuration.yml` schema - in
[docs/SERVER.md](docs/SERVER.md).

# Client

Two forms (both in the single default binary): the **Fyne GUI client**
(`umbralink client`, manages identities/servers, QR import) and the
**headless console client** (`-headless`, or `-tags nogui` builds).

```sh
umbralink keygen -name a -password secret
# -> Public key: umbralink-key-v1:ed25519+ml-dsa-65:<base64>
# -> Key ID:          <12 chars, to identify a join request out-of-band>
```

| Flag | Meaning |
|------|---------|
| `-headless` | Run the console client instead of the Fyne GUI |
| `-host` / `-port` / `-path` | Server address (default port `8443`, path `/umbralink`) |
| `-identity` | Identity file path (default platform config dir) |
| `-name` | Override the client name from the identity file |
| `-password` / `-password-stdin` | Passphrase for the identity key (or `UMBRALINK_PASSWORD`) |
| `-ca` / `-pin` / `-server-name` | Server certificate verification (CA bundle / SHA‑256 pin / SNI) |
| `-insecure` | Skip certificate verification entirely (development only) |
| `-service` | (headless) Expose a service, repeatable: `name:port/proto[,port/proto...]` |
| `-service-addr` | (headless) Where the client's own services are dialed locally (default `127.0.0.1`) |
| `-exit-after` | (headless) Exit after a duration, e.g. `30s` |
| `-require-verified` | Refuse tunnels to peers not marked verified (strict trust mode) |

Example exposing a local app as a service to the network:

```sh
umbralink client -headless -host vpn.example.com -pin <FINGERPRINT> -password secret \
                -service app:9000/tcp,53/udp
```

Keep‑alive / reconnection / power saving, the GUI **Log** tab, identity
storage, and certificate pinning are documented in
[docs/CLIENT.md](docs/CLIENT.md), the trust model behind
`-require-verified` in [docs/security/SECURITY.md](docs/security/SECURITY.md).

# How the data path works

* After authenticating, the server sends each client the **topology**: every peer, its loopback IP, and the services it exposes that this client may reach.
* For each permitted remote service, the client **binds a local TCP/UDP listener at the peer's loopback IP** (e.g. `127.0.42.1:80`).
* A local connection on that listener is forwarded into a WebTransport stream. The server then **dials the owning peer's local address** (`<listen-address>:<port>`, default `127.0.42.1:<port>`), or relays between two streams for client‑to‑client traffic.
* The bidirectional relay is **blocking** and closes each direction with a proper half‑close (FIN) so a request/response completes with clean EOF on both sides.
* Every service **owner** periodically probes its local ports and reports the result (only *changes* travel over the tunnel). The GUI shows each service as `✓ reachable` / `✗ unreachable`, UDP ports can't be verified without application cooperation, so UDP‑only services stay `• unknown`.

That's the whole trick: *local loopback address* in → *WebTransport* out → *owner's local service*.

# Documentation

* [docs/SERVER.md](docs/SERVER.md) - server: commands, TLS, authentication, join requests, web UI, `configuration.yml`
* [docs/CLIENT.md](docs/CLIENT.md) - client: identity, flags, keep‑alive, log, certificate pinning
* [docs/security/SECURITY.md](docs/security/SECURITY.md) - security overview: transport/E2E encryption, authentication, trust model, access control, local data, web UI/HTTP API
* [docs/HTTP-API.md](docs/HTTP-API.md) - local HTTP action API: tokens, endpoints, data types, Swagger and access logs
* [docs/RELEASES.md](docs/RELEASES.md) - release workflow, signing keys, F‑Droid repository
* [docs/REPO.md](docs/REPO.md) - repository layout
* [docs/configuration.example.yml](docs/configuration.example.yml) - fully commented config schema
* [deploy/docker/DOCKER.md](deploy/docker/DOCKER.md) - Docker deployment guide (server + client roles)
* [deploy/client/setup.sh](deploy/client/setup.sh) - one-line Linux client installer (user service, autostart)
* [.github/workflows/README.md](.github/workflows/README.md) - the GitHub-side settings the Actions pipelines need
* [AGENTS.md](AGENTS.md) - guidance for agentic/automated development
