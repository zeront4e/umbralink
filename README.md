<img src="./umbralink.png" alt="umbralink logo" width="400px">
<br>

# umbralink

A small, cross‑platform tunnel built on **WebTransport** (HTTP/3 over QUIC with TLS 1.3). An alternative to VPNs and mesh-solutions (like ZeroTier or Hamachi) to connect devices with each other. No root-access, no services, no subscriptions and everything is open source.

# Features

* 🌐 **One cross‑platform binary** — headless server or GUI-/console-client (Windows and Linux), Android-client, Docker server image
* 🛰️ **WebTransport** (HTTP/3 with QUIC with TLS 1.3) — all TCP *and* UDP flows over a single tunnel
* 🏠 **Loopback addressing** — reach any peer's service by dialing its `127.0.42.x:port` on your own machine
* 🔐 **Hybrid post‑quantum identities** (Ed25519 + ML‑DSA‑65) — a signature is valid only if *both* halves verify
* 🛡️ **End‑to‑end encryption** between clients — the relay server sees only ciphertext, with no plaintext fallback (fails closed)
* 🤝 **Manual peer verification** — out‑of‑band fingerprint compare, key pinning and strict mode (no trust‑on‑first‑use)
* 👋 **Join‑request onboarding** — a new device connects via a secret path, shows a key ID, an admin approves it in the web UI
* 🖥️ **Admin web UI** — live‑validated config editor, logs, join approval, auth mandatory, loopback‑only
* 🔄 **Hot config reload** — atomic and validated, add/remove clients or services without restarts
* 📜 **Flexible TLS** — self‑signed, own cert/key, or in‑process Let's Encrypt (ACME-client) with auto‑renewal
* 📱 **Android first‑class** — APK, QR‑code import (camera/file/paste), wake‑lock and foreground‑service keep‑alive, automatic reconnect after network drops, and a configurable idle cutoff that releases the connection to save power
* 🚦 **Access control & status** — per‑service access lists, reachability probes, service icons

# Design (how it works)

A headless **server** (with an optional configuration web-ui) and one or more **clients**. Each peer gets a unique **loopback IP** from a configurable subnet (`server.subnet`, default `127.0.42.0/24`, inside `127.0.0.0/8`). A client can then reach another peer's (or the server's) local services by simply dialing that peer's loopback IP + port on its own machine.

```
            internet / LAN
      +------------------------------------------------+
      |  server (Z) with 127.0.42.1 as internal ip     |
      |  exposes web app on 127.0.42.1:80              |
      |  and binds to public ip (e.g. 203.0.113.10)  |
      +-------\-------------------------------/--------+
               \                             /
      WebTransport to 203.0.113.10     WebTransport to 203.0.113.10
               /                                  \
            client A                            client B
      internal ip: 127.0.42.2             internal ip: 127.0.42.3
```

* To reach **server Z's** web app from client A: `curl http://127.0.42.1:80/` (A's local listener at the server's peer IP)
* To reach **client A's** app (running on A at A's own `127.0.0.1:9000`) from client B: `curl http://127.0.42.2:9000/` (B's local listener at A's peer IP)

Every connection is authenticated per‑client with a **hybrid post‑quantum identity** (Ed25519 + ML‑DSA‑65), and client‑to‑client traffic is **end‑to‑end encrypted** so the relay server cannot read it. The transport itself uses hybrid post‑quantum key exchange. Which services each client may reach lives in a single `configuration.yml` that the server reloads at runtime.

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

# Build

One-time setup (optional): `./build/setup.sh` makes the checkout self-sufficient — it detects what is already installed and, with your confirmation, downloads anything missing into `./third_party` (a project-local Go if none is usable, plus the Android toolchains below). It never installs anything on the host system.

```sh
./build/build.sh                 # amd64 with GUI + AppImage, arm64 headless
./build/build.sh --no-gui        # only the pure-Go headless binaries (no Fyne GUI)
./build/build.sh --no-appimage   # bare binaries, no AppImage
./build/build.sh --gui-arch both # build the GUI for every arch (needs the cross C toolchain + GL/X11 libs)
./build/build.sh --arch amd64    # only one arch (amd64|arm64|both)
./build/build.sh --version 1.2.3 # bake a specific version string into the binary
```

Artifacts land in `./dist`:

* `umbralink-<os>-<arch>` -> unified binary (headless server + console client + Fyne GUI)
* `umbralink-<version>-<abi>.AppImage` -> portable GUI launcher (GUI builds): a real AppImageType 2 image with the `.desktop` entry and the icon embedded — no absolute paths, fully relocatable. `appimagetool` is downloaded into `./third_party` on first use. Like the bare GUI binary it still needs the system's OpenGL/X11 runtime libraries.

By default only amd64 is built with the GUI (it needs CGO + the target's OpenGL/X11 libraries), arm64 is the pure-Go headless build. `--gui-arch amd64|arm64|both|none` controls which archs attempt the GUI build, and any target whose GUI build cannot be made (no C compiler, missing GL/X11 libs) falls back to headless automatically.

You can also build directly:

```sh
go build -o umbralink ./cmd/umbralink             # unified binary (GUI needs CGO + OpenGL/X11 dev libs)
go build -tags nogui -o umbralink ./cmd/umbralink # headless only (pure Go, cross-compiles)
```

### Android (APK)

An installable **arm64-v8a** APK of the GUI client is built with the Fyne CLI (should work on Android devices from ~2018 or newer). Every toolchain dependency (JDK 17, NDK r26b, SDK platform 34 + build-tools, fyne CLI) is downloaded into `./third_party` — nothing is installed on the host system:

```sh
./build/setup-android.sh     # one-time: fetch the toolchains into ./third_party
./build/setup-signing-key.sh # one-time: create the release signing key in ./android-signing
./build/build-android.sh     # -> dist/umbralink.apk (arm64-v8a), release-signed
```

The APK is signed with the release signing key in `./android-signing/`
(gitignored, keep it backed up and never commit it) — pass `--key FILE
--cert FILE` to use another key, or `--debug` for a throwaway local build
signed with the public Fyne debug certificate. Copy the APK to the device (or
`adb install dist/umbralink.apk`) and install it. Releases are signed in CI
with the `ANDROID_SIGNING_KEY` / `ANDROID_SIGNING_CERT` secrets.

#### Install via F-Droid (custom repository)

Android builds are also published to this project's own F-Droid repository, so
installs and updates go through F-Droid:

1. Install [F-Droid](https://f-droid.org) (Droid-ify and Neo Store accept the
   same repository).
2. In F-Droid open **Settings → Repositories → Add repository (+)** and enter
   `https://zeront4e.github.io/umbralink` — the client appends `/fdroid/repo`
   automatically, so the repository files are fetched from
   `https://zeront4e.github.io/umbralink/fdroid/repo`.
3. Confirm that the repository signing certificate fingerprint matches:

   ```
   SHA-256: 19ff0224a3632208f8b4757bbbdd0b08fac51fc89d0637e6fb69f7783b8c2c37
   ```

4. Go back, pull to refresh the repository, search for **umbralink** and
   install. New stable releases show up as F-Droid updates.

The repository is updated automatically by the release workflow whenever a
stable version is released (prereleases are not published). The APK served from
the repository is the same release‑signed build as the GitHub release asset.

While a session is connected, the app holds a **partial wake lock**, runs a **foreground service** with a persistent notification, and sends QUIC keep‑alive pings — so the tunnel survives the app being backgrounded. If the network drops (Wi‑Fi ⇄ mobile data, tunnels, sleep), the client **reconnects automatically** with a bounded backoff, the identity stays unlocked in memory, so no passphrase prompt appears for a reconnect.

To keep the battery cost bounded, the app **stops when the tunnel is idle**: after 10 minutes without any application using a tunneled port (and with no peer using one of your exposed services) it disconnects and releases the wake lock and the notification. Bring umbralink back to the foreground and it reconnects (the timer is suspended while the app is in the foreground). There is no per‑peer accounting here: any open tunnel — including a quiet SSH session — counts as "in use", so a long‑lived connection is never killed.

These controls are under **Settings → Connection** and are saved in `settings.json`:

| Setting | Default | Meaning |
|---|---|---|
| Keep connection alive | on | Reconnect after network drops and hold the Android wake lock / foreground service. Turn it off to keep the session only while the app is open (no background elevation, no automatic reconnect). |
| Disconnect when idle | on | Release the connection after the idle window when nothing uses it. |
| Idle timeout | 10 minutes | The window (1–1440 minutes). |
| Maximum reconnect delay | 30 seconds | Cap for the exponential retry delay (5–600 seconds), the first retry is quick. |

Rough idle cost while connected (to size the defaults): the QUIC keep‑alive and latency pings plus one reachability refresh per service amount to **about 1–3 KB per minute**, and a radio wake‑up about every 20 seconds. The idle cutoff is what makes leaving the app backgrounded overnight cheap, without it, an idle session still keeps the radio moderately busy.

## Releasing

Releases are driven by a **version tag** that matches the version in
[`internal/version/version.go`](internal/version/version.go). Two GitHub Actions
workflows in [`.github/workflows/`](.github/workflows/) do the work. All the
**repository-level settings** they depend on (workflow permissions, secrets,
Pages source, the `github-pages` environment's tag rule) are documented in
[`.github/workflows/README.md`](.github/workflows/README.md):

1. **`Create release tag`** (manual) — on *Actions → Create release tag → Run
   workflow* it reads the version from `internal/version/version.go` (or an
   explicit version you type in), then creates and pushes a tag of exactly that
   name (e.g. version `1.0.0` → tag `1.0.0`). It refuses to overwrite a tag
   that already exists, so bump the version and commit first if you've already
   released it.
2. **`Release`** (automatic) — triggered by any `N.N.N` / `vN.N.N` tag. It
   builds **all** artifacts for that version and opens a GitHub release listing
   every commit since the previous release:
   * **Linux amd64** — unified binary with the Fyne GUI + a portable
     **AppImage** (`umbralink-<version>-x86_64.AppImage`);
   * **Linux arm64** — pure‑Go headless binary;
   * **Android** — version‑suffixed **APK**
     (`umbralink-android-arm64-v<version>.apk`);
   * **Docker** — the one‑image server/client build, pushed to
     **`ghcr.io/zeront4e/umbralink:<version>`** and
     **`:latest`** (public, plus a `:<sha>` tag);
   * **F-Droid repository** — stable releases are added to the project's custom
     F-Droid repository on GitHub Pages (`https://zeront4e.github.io/umbralink`,
     files under `/fdroid/repo/`), built and signed by the standalone
     [`tools/fdroidrepo`](tools/fdroidrepo/README.md) tool in the Android job
     and deployed by the `publish-fdroid` job;
   * a **`CHECKSUMS.txt`** of every uploaded artifact.

So to ship a release you only change the version in
`internal/version/version.go`, commit it, and run the *Create release tag*
workflow. To pull the published image:

```sh
docker pull ghcr.io/zeront4e/umbralink:<version>
```

### Android signing key (one-time setup)

The release APK is signed with a dedicated release key, not the public Fyne
debug key. Generate it once (output stays in the gitignored `android-signing/`):

```sh
./build/setup-signing-key.sh --out ./android-signing
gh secret set ANDROID_SIGNING_KEY  < ./android-signing/release-key.b64
gh secret set ANDROID_SIGNING_CERT < ./android-signing/release-cert.b64
```

Or create the two secrets `ANDROID_SIGNING_KEY` and `ANDROID_SIGNING_CERT` in
*Settings → Secrets and variables → Actions* with the contents of the two
`.b64` files. Back the key up and keep it unchanged: the APK signature is the
app's identity to Android and F-Droid, so rotating the key forces existing
installs to be uninstalled before they can upgrade. (Switching from the old
debug-signed builds to the first release-key build requires that one-time
uninstall as well.)

### F-Droid repository (one-time setup)

The `publish-fdroid` job deploys the generated repository directory to GitHub
Pages. Before the first stable release that should publish it:

1. **Create the repository signing key** — the index JARs (`entry.jar`,
   `index-v1.jar`) are signed with a dedicated key, its certificate fingerprint
   is what F-Droid shows when a user adds the repository. Generate the key
   once (output stays in the gitignored `fdroid-repo-signing/`):

   ```sh
   ./tools/fdroidrepo/scripts/setup-key.sh --out ./fdroid-repo-signing
   ```

   Add the two printed base64 values as GitHub Actions secrets
   `FDROID_REPO_KEY` and `FDROID_REPO_CERT` (the script prints the
   `gh secret set` commands). The fingerprint it prints must match the one in
   [Install via F-Droid](#install-via-f-droid-custom-repository), if you
   generate a new key, update that value.
2. **Enable GitHub Pages**: repo *Settings → Pages → Build and deployment →
   Source: **GitHub Actions***.
3. The app metadata shown in F-Droid lives in
   [`build/fdroid/app.json`](build/fdroid/app.json), the icon is
   `build/assets/umbralink-icon.png`.

The `tools/fdroidrepo` tool is a standalone Go module
(`github.com/zeront4e/fdroidrepo`) and works for any Android app — see
[its README](tools/fdroidrepo/README.md) and the agent skill under
`tools/fdroidrepo/skill/`.

# Quick start (end to end)

```sh
./build/build.sh
P=./dist/umbralink-linux-amd64

# 1. Create a starter configuration.yml
$P server init

# 2. Generate a client identity (prints the public key token, fingerprint, key ID)
$P keygen -name a -password secret
#    -> Public key: umbralink-key-v1:ed25519+ml-dsa-65:<base64>

# 3. Register that client on the server (assign its loopback IP).
#    (Or skip this: connect via the join endpoint and approve the request
#    in the web UI — see "Join requests".)
$P server client add -name a -ip 127.0.42.2 -key umbralink-key-v1:ed25519+ml-dsa-65:<base64>

# 4. Run the server (terminal 1). Prints the cert fingerprint.
$P server -config configuration.yml

# 5. Run a client (terminal 2). -headless runs the console client (without it,
#    the Fyne GUI opens and auto-connects). -insecure skips cert verification (dev only).
#    (Dial the address the server listens on — 127.0.0.1 works for the init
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
scenario: `./test/local/test.sh` — see `test/local/README.md`.

# Server

### Commands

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

### TLS & certificate

* Set `server.tls.self-signed: true` (or leave `cert`/`key` empty) to **auto‑generate** a self‑signed cert (default validity 24h). The server prints its **certificate fingerprint** at startup.
* Provide your own with `server.tls.cert` / `server.tls.key`.
* Or obtain and renew a **Let's Encrypt** certificate in-process (ACME, HTTP‑01) with `server.tls.acme-domain` (mutually exclusive with the other options). The server issues the cert at startup — refusing to start if it cannot — and renews it automatically. The challenge is answered on `acme-http-port` (default `80`), use an unprivileged port (e.g. `8081`) in containers. See the [Docker deployment](#docker-deployment).

### Client authentication

* Each client is identified by a unique **hybrid Ed25519 + ML‑DSA‑65 public key** in the config. A client that cannot authenticate is **dropped immediately**.
* The identity is **composite**: every signature is valid only if *both* halves verify, so a future quantum adversary cannot forge it by breaking Ed25519, and a classical adversary cannot forge it by breaking ML‑DSA. The server's generated self‑signed certificate is ML‑DSA‑65, and the TLS key exchange prefers the hybrid `X25519MLKEM768` group.
* Client‑to‑client tunnels are **end‑to‑end encrypted** (see [End‑to‑end encryption](#end-to-end-encryption--peer-verification)). The server sees only ciphertext and the plaintext routing header.
* Keys expire after `server.key-expiry` (default `90d`) measured from the registration time the **server recorded** (`created-at`, set when the client is added or its join request approved), never from a timestamp the client claims — a stolen key cannot extend its own life. Entries without `created-at` fall back to the client's signed claim (legacy files).
* `server.auth-timeout` (default `10s`) bounds how long the server waits for the client's auth message.
* Devices with a **validly signed but unregistered** key are not dropped silently: they are recorded as a **join request** for admin approval (next section).
* With a `join-path` token set, join requests are only recorded on the **secret join path**, the default path `/umbralink` serves registered clients only. With no token, the default path also records join requests (back‑compat).
* **The endpoint is silent to probes.** Requests that carry no pre‑authentication data get **no reply at all** — the connection is dropped: unknown paths (instead of the old 404), plain HTTP/3 requests such as `curl` on any path (instead of the old 400), and unregistered keys on the default path (the session closes without the old “unknown client” error). So an attacker on the network cannot enumerate paths, confirm a join token, or learn which client names are registered, the only things that still get protocol replies are registered clients on the default path (whose *registered‑name* failures keep their specific error for diagnostics) and join requests on the secret join path (which must answer “awaiting admin approval”). The TLS handshake and certificate remain visible, of course — that is the endpoint itself.

### Join requests (onboarding)

Instead of pasting public keys into the config by hand, let a device request a join:

1. `server init` generates a **join-path token** and prints the endpoint, e.g.
   `https://203.0.113.10:8443/umbralink/<token>` — the real token is unique per
   server and only printed there (also shown in the web UI, with a copy
   button).
2. On the device: `umbralink keygen -name alice -password secret` — this prints
   the public key and a short **key ID**.
3. Connect with the non‑public path:
   `umbralink client -host 203.0.113.10 -path /umbralink/<token> -insecure -password secret`
4. The client reports the key ID: the console client prints it and exits
   (*"awaiting admin approval: key-id …"*), and the GUI client shows it in the
   status bar and the Identity tab.
5. In the **web UI** the request appears in the pending join table (name, key
   ID, public key, first/last seen, source). **Allow** registers the client —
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

### End-to-end encryption & peer verification

Tunnels **between clients** are end-to-end encrypted. The relay server
forwards only an opaque routing header and ciphertext, it can never read,
modify, or replay the payloads. Services **hosted by the server itself** are
deliberately *not* end-to-end encrypted: the server is the endpoint and is
supposed to see them.

How it works:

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

**Trust model.** By default each peer's identity key comes from the server
("server directory"). That protects you from a *passive* server but not from
an actively malicious one that substitutes a key. To close that gap, compare a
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

### Runtime reload

The server watches the config file and **reloads atomically**: the new file is parsed and fully validated first, and only then swapped in. If it is invalid, the **previous config stays in effect**. This is how you add/remove clients or services without restarting.

### Web UI

The server ships a small management page for configuring the running server
without leaving the terminal:

* Default address: **http://127.0.0.1:7243/** (change with
  `umbralink server -webui 127.0.0.1:9000`, disable with `-webui off`).
* **Structured editor.** Tabs edit every option in `configuration.yml` without
  touching YAML: *Server settings* (`name`, `listen`, `subnet`, `local-ip`,
  `key-expiry`, `auth-timeout`, `max-sessions`, `max-sessions-per-ip`,
  `service-probe-interval`, `join-path`, `join-request-expiry`), *TLS* (self-signed / cert+key / Let's Encrypt ACME),
  *Clients* (add/edit/remove, the local IP can be auto-assigned), and
  *Services* (owner, ports, access, listen address, icon, HTTP service).
  **Validation runs
  live as you type** (the page checks the document against the server without
  saving and clears the error once it is fixed), **Save** then applies it
  atomically — the same reload path the file watcher uses. An invalid change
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
  `server-webui-secret.txt` — the plaintext password never lives on disk.
  `umbralink server init` creates one automatically for a fresh install.
  Closing the page then requires HTTP basic auth (any username). Deleting or
  emptying the file **locks the UI** (`503`) until a password is restored;
  rotation takes effect on the next request, no restart needed.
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

### `configuration.yml` reference

A fully commented example covering every option is in
[`docs/configuration.example.yml`](docs/configuration.example.yml) — copy it, paste in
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
  join-path: ""                # token of the non-public join endpoint (see Join requests), empty until "server init" mints one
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
    # http: true                # optional: marks an HTTP service, adding a
                                # browser button/link that opens it at
                                # http://<owner loopback ip>:<first tcp port>/
    ports:
      - { port: 80, protocol: tcp }
    access: all                 # "all" (or "any"/"*") or a list of client names
    # listen-address: 127.0.0.1  # where the owner listens locally (default 127.0.0.1)
  - name: app
    owner: a
    ports:
      - { port: 9000, protocol: tcp }
      - { port: 53, protocol: udp }
    access: [b]                 # only client b may reach a's app
```

Durations accept `90d`, `7w`, `24h`, `30m`, or bare seconds (`300`).

# Client

Two forms (both are included in the single default binary):

* **Fyne GUI client** (default) — `umbralink client ...`, a graphical UI to manage identities and servers and scan QR codes. The same command-line flags seed the auto‑connect target (explicit flags override the saved entry for that run), and `-password` / `UMBRALINK_PASSWORD` unlock the identity without a passphrase dialog.
* **Headless console client** — `umbralink client -headless ...` (or build with `-tags nogui` for a binary that contains only the headless form).

### Generate / manage the identity

```sh
umbralink keygen -name a -password secret
# -> Public key: umbralink-key-v1:ed25519+ml-dsa-65:<base64>
# -> Key ID:          <12 chars, to identify a join request out-of-band>
```

The keypair is stored **encrypted** (with your passphrase) at:

* `~/.config/umbralink/identity.json` (Linux)
* `%AppData%\umbralink\identity.json` (Windows)
* `/data/data/<pkg>/files/umbralink/identity.json` (Android, the app's private files dir)

Override the location with `-identity`. The passphrase comes from `-password`, the `UMBRALINK_PASSWORD` env var, `-password-stdin`, or an interactive prompt. On Android the passphrase can live in the OS keychain (unlocked via biometrics).

### Flags

| Flag | Meaning |
|------|---------|
| `-headless` | Run the console client instead of the Fyne GUI (only mode in `-tags nogui` builds) |
| `-host` | Server host (name or IP) — required for `-headless`, the GUI auto‑connects when given |
| `-port` | Server port (default `8443`) |
| `-path` | WebTransport path (default `/umbralink`, use the server's join path to request a join) |
| `-identity` | Identity file path (default platform config dir) |
| `-name` | Override the client name from the identity file |
| `-password` | Passphrase for the identity key (or `UMBRALINK_PASSWORD`), the GUI unlocks non‑interactively |
| `-password-stdin` | Read the passphrase from stdin |
| `-ca` | PEM file with the CA/bundle to verify the server against |
| `-pin` | Base64 SHA‑256 of the server leaf cert to pin |
| `-server-name` | TLS SNI override (useful when dialling by IP) |
| `-insecure` | Skip certificate verification entirely (development only) |
| `-service` | (headless) Expose a service, repeatable: `name:port/proto[,port/proto...]` |
| `-service-addr` | (headless) Address the client's own services are dialed at locally (IP or hostname, default `127.0.0.1`) — set it to reach services outside the client's network namespace, e.g. a sibling container or the host gateway |
| `-exit-after` | (headless) Exit after a duration, e.g. `30s` |
| `-require-verified` | Refuse client-to-client tunnels to peers not marked verified (strict trust mode) |
| `-ping` | (headless) Reserved for future use |

Example exposing a local app as a service to the network:

```sh
umbralink client -headless -host vpn.example.com -pin <FINGERPRINT> -password secret \
                -service app:9000/tcp,53/udp
```

### Keep‑alive, reconnection and power saving (GUI)

The GUI client supervises its session: after a network drop it reconnects on its own, with a quick first retry and an exponential backoff capped by **Settings → Connection → Maximum reconnect delay** (default 30s). Rejected/expired keys, a wrong join path and TLS verification failures are *not* retried — the app says why and stops. The unlocked identity is kept in memory for the process lifetime, so reconnects and later manual connects need no passphrase prompt.

Power saving is symmetric: while the app is in the foreground the idle cutoff is suspended, once it is backgrounded, a session with **no application using a tunneled port and no peer using one of your services** is closed after the idle window (default 10 minutes), and the Android wake lock / foreground service are released. The next time the app is in the foreground the cached entry reconnects (unless the user disconnected explicitly). Open tunnels — even a quiet one — count as "in use" and keep the session alive.

Idle traffic is intentionally low: the reachability probes only report *changes* (plus a 60s refresh), the latency ping slows from 2s to 30s when idle, and the QUIC keep‑alive runs every 20s — roughly **1–3 KB per minute** and one radio wake‑up per 20s while connected. The idle cutoff is what avoids that cost when the phone is left alone.

The headless client does not do idle disconnection (it is meant to stay up), it keeps its session alive as before.

### Log (GUI)

The **Log** tab shows what the client actually did and is doing — connects and disconnects, reconnects, listeners, peer pairings, probe failures and errors — instead of leaving the user with a one‑line status bar. The same lines the app writes to the console are captured.

* **Default view:** the live log of the current app session, auto‑scrolling to the newest entry. Scrolling up stops the auto‑scroll so you can read, scrolling back to the bottom resumes it.
* **Show:** switch the time span — *Live* (this session), *15 min*, *1 hour*, *6 hours*, *24 hours*, or *all kept*.
* **Level:** *Debug*, *Info* (default), *Warn* or *Error*. This is both the minimum level **recorded** and the minimum level **shown**, lower levels are not written at all.
* **Keep:** how long entries are retained — *6 hours*, *1 day* (default), *3 days* or *7 days*. Expired entries are pruned from memory and from the history file.
* **Record log entries:** turn recording off without deleting what is already there (the tab then shows a notice, and the existing entries stay readable).
* **Copy** puts the currently shown entries (timestamped, one per line) on the clipboard, **Clear** deletes the whole history after a confirmation.

The history lives in `umbralink.log` in the client data directory, one JSON object per line (`{"t":<unix ms>,"l":"info","m":"..."}`), so it can be grepped or attached to a bug report. It is bounded: the in‑memory ring keeps the most recent 5000 lines, the file is rewritten as entries expire, and the tab renders at most the most recent 500 matching entries (the notice above the list says when a narrower span is needed). The console output keeps going to stderr with a timestamp and level regardless of these settings. The log settings are saved in `settings.json`.

### Pinning the server certificate

Trust on first use via the fingerprint the server prints:

```sh
umbralink client -host vpn.example.com -pin <BASE64-FINGERPRINT> -password secret
```

`-ca` verifies against your own CA, `-insecure` disables verification (never do this in production).

# Docker deployment

Run the server on a dynamic-DNS domain (e.g. `vpn.example.com`)
with a single compose file:

* **`deploy/docker/compose.yml`** — the umbralink server. The QUIC data plane
  is published directly on `443/udp` using a **Let's Encrypt certificate the
  server obtains and renews in-process** (ACME, HTTP‑01 — there is no
  sidecar, since stock Caddy cannot proxy WebTransport), so clients rely on
  normal system trust — no pinning needed. The challenge is answered on
  container port `8081` (unprivileged), which compose maps to host `80`. The
  management web UI is **host-only** (`127.0.0.1:7243`, never
  internet-reachable). All server state, including the ACME state, lives in
  `deploy/docker/data/` next to the file (created on first start).

```sh
docker compose -f deploy/docker/compose.yml up -d --build
```

If the certificate cannot be issued at startup (no internet, the domain not
resolving to this host yet, or `80/tcp` not forwarded), the server refuses
to start and retries every 30 s — there is no self-signed fallback.
Renewals take effect in-process on the next handshake, with no restart.

The container runs **unprivileged** as a configurable UID/GID (default
`1000:1000`, via `UMBRALINK_UID`/`UMBRALINK_GID` in the environment), and
every data file is owned by that user — so `deploy/docker/data/` is directly
readable/editable from the host.

The **same image** also runs an outbound-only **client peer**: with
`UMBRALINK_ROLE=client` (the ready-made **`deploy/docker/compose.client.yml`**)
it dials the server over QUIC/UDP, publishes **no** ports, seeds its identity
(`client-data/identity.json`) on first boot, and auto-reconnects. It both
reaches the server's / other clients' services and exposes its own local
services. By default those services must listen on `127.0.0.1:<port>` inside
the container's network namespace, to expose a service that lives elsewhere
(a sibling container or the host) set `UMBRALINK_SERVICE_ADDR` to its address
instead of sharing a network namespace or using host networking.

See **`deploy/docker/DOCKER.md`** for the full guide — the **server** role
(first-boot artifacts, the web-UI password, the security notes, the router
forwards `80/tcp` / `443/udp`) and the **client** role (the networking model,
identity/registration, and `UMBRALINK_*` configuration). There is also a
non-Docker, systemd-based install for a homeserver in **`deploy/homeserver/`**.

# How the data path works

* After authenticating, the server sends each client the **topology**: every peer, its loopback IP, and the services it exposes that this client may reach.
* For each permitted remote service, the client **binds a local TCP/UDP listener at the peer's loopback IP** (e.g. `127.0.42.1:80`).
* A local connection on that listener is forwarded into a WebTransport stream. The server then **dials the owning peer's local address** (`<listen-address>:<port>`, default `127.0.42.1:<port>`), or relays between two streams for client‑to‑client traffic.
* The bidirectional relay is **blocking** and closes each direction with a proper half‑close (FIN) so a request/response completes with clean EOF on both sides.
* Every service **owner** (the server for its own services, a client for the services it exposes) periodically probes its local ports and reports the result. The GUI shows each service as `✓ reachable` / `✗ unreachable`, UDP ports can't be verified without application cooperation, so UDP‑only services stay `• unknown`. The probe cadence itself is cheap and local, only a **changed** reachability (or a 60s refresh) is sent over the tunnel, so an idle session is not kept busy by status chatter. Server side is tuned with `server.service-probe-interval` (default `5s`), clients probe every `5s` while in use and every `15s` when idle.

That's the whole trick: *local loopback address* in → *WebTransport* out → *owner's local service*.

# Repository layout

The tree is organized as a pipeline: **source** (`cmd/`, `internal/`,
`tools/` — the Go module root) → **build** (`build/` → `dist/`) →
**deploy** (`deploy/`), with **docs** (`docs/`) and **tests** (`test/`)
alongside.

```
cmd/umbralink/                  CLI entrypoints (server, client [GUI default, -headless for console], keygen, peers)
internal/server/                config-driven server, sessions, topology, TLS/auth, relay
internal/client/                WebTransport client, local listeners, identity + peer-trust stores, QR,
                                activity/idle watchdog and the keep-alive Keeper (reconnect backoff)
internal/ui/                    Fyne GUI (compiled by default, excluded with -tags nogui), incl. keep-alive policy
internal/e2e/                   end-to-end encryption between clients (pairing handshake + record/datagram sealing)
internal/config/                configuration.yml schema, strict validation, runtime watch
internal/protocol/              data-header codec (TCP/UDP/pairing) and topology messages
internal/probe/                 service-port reachability checks (server + client)
internal/security/              composite Ed25519+ML-DSA-65 identity + client TLS options / pinning
internal/keepalive/             background keep-alive on Android (wake lock + battery exemption)
internal/platform/              native hooks (Android) with portable fallbacks
internal/version/               name/version (overridable via -ldflags)
tools/                          Go build helpers (apkpatch, manifestpatch — run via `go run`) and
                                fdroidrepo — standalone tool/module (github.com/zeront4e/fdroidrepo) that
                                builds and signs the custom F-Droid repository (+ its README and skill/)
docs/DESIGN.md                  product intent and rationale
docs/configuration.example.yml  fully commented config schema (kept in sync with internal/config)
AGENTS.md                       guidance for agentic/automated development
build/                          build + setup scripts: build.sh (binaries + AppImage into ./dist),
                                build-android.sh (APK into ./dist), setup.sh / setup-android.sh
                                (toolchains into ./third_party), setup-signing-key.sh (release APK
                                signing key into ./android-signing), debug-android.sh (on-device helper)
build/assets/                   build inputs (app icon used by the Android + AppImage builds)
build/fdroid/app.json           app metadata published in the F-Droid repository index
build/android/signing/          committed public Fyne debug signing assets (--debug only)
test/local/                     end-to-end local test: server + two clients + join flow (test.sh)
deploy/docker/                  Docker image — one image, two roles (server + client via UMBRALINK_ROLE)
                                + server-/client-entrypoint.sh, compose.yml + compose.client.yml, DOCKER.md, state in data/ (server) + client-data/ (client)
deploy/homeserver/              non-Docker homeserver install (systemd): setup.sh + instructions
dist/                           build output (gitignored)
third_party/                    toolchains and caches (gitignored, populated by build/setup*.sh)
```
