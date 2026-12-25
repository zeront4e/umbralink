# Client

Details for running the client. The quick start in the main [README](../README.md)
gets you connected. This page is the reference.

## Two forms

Both are included in the single default binary:

* **Fyne GUI client** (default) - `umbralink client ...`, a graphical UI to manage identities and servers and scan QR codes. The same command-line flags seed the auto‑connect target (explicit flags override the saved entry for that run), and `-password` / `UMBRALINK_PASSWORD` unlock the identity without a passphrase dialog.
* **Headless console client** - `umbralink client -headless ...` (or build with `-tags nogui` for a binary that contains only the headless form).

## Generate / manage the identity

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

## Flags

| Flag | Meaning |
|------|---------|
| `-headless` | Run the console client instead of the Fyne GUI (only mode in `-tags nogui` builds) |
| `-host` | Server host (name or IP) - required for `-headless`, the GUI auto‑connects when given |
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
| `-service-addr` | (headless) Address the client's own services are dialed at locally (IP or hostname, default `127.0.0.1`) - set it to reach services outside the client's network namespace, e.g. a sibling container or the host gateway |
| `-exit-after` | (headless) Exit after a duration, e.g. `30s` |
| `-require-verified` | Refuse client-to-client tunnels to peers not marked verified (strict trust mode) |
| `-ping` | (headless) Reserved for future use |

Example exposing a local app as a service to the network:

```sh
umbralink client -headless -host vpn.example.com -pin <FINGERPRINT> -password secret \
                -service app:9000/tcp,53/udp
```

## As a systemd user service (Linux, one line)

To run the headless client on a box that is up at boot, `deploy/client/setup.sh`
(no root, no Go - everything under your `$HOME`) installs the release's
pure‑Go **headless** asset for your architecture (`umbralink-linux-<arch>-headless`
- the plain amd64 asset is the CGO/Fyne GUI build, which cannot even run on a
machine without the OpenGL/X11 runtime libraries) and sets it up as a systemd
**user** service:

```sh
curl -fsSL https://raw.githubusercontent.com/zeront4e/umbralink/main/deploy/client/setup.sh -o umbralink-setup.sh && bash umbralink-setup.sh
```

The script checks for a newer release (downloading only with consent, and
verifying the SHA‑256 against the release's `CHECKSUMS.txt` before the old
binary is replaced), creates the client identity with `umbralink keygen` when
there is none yet, writes the unit file, and enables the service plus
lingering (so it starts at boot, not only at login - when enabling lingering
needs root, it prints the exact command). With the user's explicit consent it
stores the identity passphrase in `~/.config/umbralink/service.env` (mode
`0600`, loaded via `EnvironmentFile=`) - without that file autostart is
impossible, since at boot there is no terminal to prompt. The unit itself
contains no secret.

Everything the user owns for umbralink ends up in one directory -
`~/.config/umbralink/` (the script installs itself there as `setup.sh`,
next to `identity.json`, `service.env`, `settings.json`, `umbralink.log`);
the only files outside it are the binary (`~/.local/bin/umbralink`) and the
unit (`~/.config/systemd/user/umbralink.service`, where the user manager
requires it). The unit runs the client with `-identity` pointing at the
managed identity file and uses the `%h` home specifier, so it stays correct
even when `$HOME` contains spaces. Re‑running `~/.config/umbralink/setup.sh`
is the update path: it restarts the service only when the binary, the
passphrase file or the unit actually changed.

Unattended (same env‑var names as the [Docker client role](../deploy/docker/client-entrypoint.sh)):

```sh
UMBRALINK_SERVER_HOST=vpn.example.com \
UMBRALINK_CLIENT_NAME=laptop \
UMBRALINK_PASSWORD='the identity passphrase' \
UMBRALINK_PIN='<fingerprint printed by umbralink server>' \
bash umbralink-setup.sh -y
```

Also honored: `UMBRALINK_SERVER_PORT`, `UMBRALINK_PATH`, `UMBRALINK_SERVICES`,
`UMBRALINK_CA`, `UMBRALINK_INSECURE=1`, `UMBRALINK_SERVER_NAME`,
`UMBRALINK_SERVICE_ADDR`. All values that end up in the unit file are
allow‑list validated - an env var cannot inject unit‑file or command text.
Uninstall: `systemctl --user disable --now umbralink.service`, then remove
`~/.config/systemd/user/umbralink.service`, `~/.config/umbralink/` and
`~/.local/bin/umbralink`.

## Keep‑alive, reconnection and power saving

While a session is connected, the app holds a **partial wake lock** (Android),
runs a **foreground service** with a persistent notification, and sends QUIC
keep‑alive pings - so the tunnel survives the app being backgrounded. If the
network drops (Wi‑Fi ⇄ mobile data, tunnels, sleep), the client **reconnects
automatically** with a bounded backoff, the identity stays unlocked in
memory, so no passphrase prompt appears for a reconnect.

The GUI client supervises its session: after a network drop it reconnects on
its own, with a quick first retry and an exponential backoff capped by
**Settings → Connection → Maximum reconnect delay** (default 30s). Rejected/expired keys, a wrong join path, certificate-pin mismatches and TLS verification failures are *not* retried - the app says why and stops. The unlocked identity is kept in memory for the process lifetime, so reconnects and later manual connects need no passphrase prompt.

Power saving is symmetric: while the app is in the foreground the idle cutoff
is suspended, and once it is backgrounded **with the cutoff enabled**, a
session with **no application using a tunneled port and no peer using one of
your services** is closed after the idle window (default 10 minutes), and the
Android wake lock / foreground service are released. The next time the app is
in the foreground the cached entry reconnects (unless the user disconnected
explicitly). Open tunnels - even a quiet one - count as "in use" and keep the
session alive. The cutoff is **off by default**: an established session simply
stays up while idle (the background cost is the 1–3 KB per minute noted
below). Turn it on in Settings to drop idle sessions and let the device sleep.

Idle traffic is intentionally low: the reachability probes only report
*changes* (plus a 60s refresh), the latency ping slows from 2s to 30s when
idle, and the QUIC keep‑alive runs every 20s - roughly **1–3 KB per minute**
and one radio wake‑up per 20s while connected. The idle cutoff is what avoids
that cost when the phone is left alone.

The headless client does not do idle disconnection (it is meant to stay up),
it keeps its session alive as before.

These controls are under **Settings → Connection** and are saved in `settings.json`:

| Setting | Default | Meaning |
|---|---|---|
| Keep connection alive | on | Reconnect after network drops and hold the Android wake lock / foreground service. Turn it off to keep the session only while the app is open (no background elevation, no automatic reconnect). |
| Disconnect when idle | off | Opt-in power saving: release the connection after the idle window when nothing uses it. Off by default so an idle session just stays connected. |
| Idle timeout | 10 minutes | The window (1–1440 minutes). |
| Maximum reconnect delay | 30 seconds | Cap for the exponential retry delay (5–600 seconds), the first retry is quick. |

## Log (GUI)

The **Log** tab shows what the client actually did and is doing - connects and disconnects, reconnects, listeners, peer pairings, probe failures and errors - instead of leaving the user with a one‑line status bar. The same lines the app writes to the console are captured.

* **Default view:** the live log of the current app session, auto‑scrolling to the newest entry. Scrolling up stops the auto‑scroll so you can read, scrolling back to the bottom resumes it.
* **Show:** switch the time span - *Live* (this session), *15 min*, *1 hour*, *6 hours*, *24 hours*, or *all kept*.
* **Level:** *Debug*, *Info* (default), *Warn* or *Error*. This is both the minimum level **recorded** and the minimum level **shown**, lower levels are not written at all.
* **Keep:** how long entries are retained - *6 hours*, *1 day* (default), *3 days* or *7 days*. Expired entries are pruned from memory and from the history file.
* **Record log entries:** turn recording off without deleting what is already there (the tab then shows a notice, and the existing entries stay readable).
* **Copy** puts the currently shown entries (timestamped, one per line) on the clipboard, **Clear** deletes the whole history after a confirmation.

The history lives in `umbralink.log` in the client data directory, one JSON object per line (`{"t":<unix ms>,"l":"info","m":"..."}`), so it can be grepped or attached to a bug report. It is bounded: the in‑memory ring keeps the most recent 5000 lines, the file is rewritten as entries expire, and the tab renders at most the most recent 500 matching entries (the notice above the list says when a narrower span is needed). The console output keeps going to stderr with a timestamp and level regardless of these settings. The log settings are saved in `settings.json`.

## Service notifications (GUI and headless)

Other clients can broadcast a notification for one of their services to the
clients that can access it. In the GUI:

- **Settings → Notifications** sets the maximum service notifications per time
  window (default **10 per 1 minute**) and a local global custom sound.
- Every service row in the **Services** tab has a **Notifications** button to
  mute that service and choose a per-service sound override (the button shows
  **Muted** while muted).
- Sound precedence: per-service override > global custom sound > server UI
  service sound > OS default. Supported formats are WAV, OGG Vorbis and MP3.
- The headless client reads the same `settings.json` preferences from the
  data directory (defaults: not muted, 10 per minute) and works when a
  desktop notification environment is available. Otherwise it logs a warning.

## Pinning the server certificate

Trust on first use via the fingerprint the server prints:

```sh
umbralink client -host vpn.example.com -pin <BASE64-FINGERPRINT> -password secret
```

`-ca` verifies against your own CA, `-insecure` disables verification (never do this in production).
