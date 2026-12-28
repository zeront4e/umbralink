# umbralink Homeserver: Diet-PI Raspberry Pi + ufw

Step-by-step guide to running an **umbralink** server (WebTransport / HTTP3 over
QUIC) as a **systemd user service** on a Diet-PI Raspberry Pi, with:

* a **Let's Encrypt** certificate (ACME HTTP-01 on port 80) - the *only* thing
  served in cleartext,
* the umbralink endpoint reachable from the internet on its HTTP/3 port
  (default **8443/udp**, TLS 1.3, hybrid post-quantum client auth),
* **ufw** installed and configured so that
  * port 80 only ever answers Let's Encrypt challenge requests,
  * only the intended HTTP/3 port is open to the internet,
  * SSH (22/tcp) is reachable **only from the LAN** `192.168.1.0/24`,
  * everything else is denied.

> **Automated installer:** `./deploy/homeserver/setup.sh` performs the steps
> of this guide end to end (packages → lingering/user manager → build +
> transfer of the umbralink binary → config + web-UI password → systemd unit
> → ufw → verification). It runs from the repo root, takes its settings from
> `deploy/homeserver/.env` (copy `.env.template` there and edit it - it
> collects the SSH target, the domain, the ACME email, the server name and
> the target architecture), checks the live state against the expected state
> and asks before applying each change (`-y`/`--yes` to skip the prompts,
> `--skip-build` to reuse the existing binary, `--no-verify` to skip the
> post-install verification). Re-running it is the update mechanism: a fresh
> binary is built and transferred only when its sha256 differs. The manual
> steps below are the reference for what the installer does and for fixing
> things it cannot.

---

## 1. Architecture

```
                 internet
                     |
                     v
   [ router ]  --- port forward:
     |            80/tcp    -> PI 192.168.1.X:80    (Let's Encrypt HTTP-01 ONLY)
     |            8443/udp  -> PI 192.168.1.X:8443  (umbralink, HTTP/3/QUIC, TLS 1.3)
     |            8443/tcp  -> PI 192.168.1.X:8443  (optional, no-op - no TCP listener)
     |
     +-------- LAN 192.168.1.0/24 ----+
             |                          |
        [ Raspberry Pi            [ laptop / phone /
          Diet-PI, ufw             other umbralink clients ]
          umbralink user service ]
```

Key properties:

* The Pi's **public name** is a real domain, e.g. `vpn.example.com`, with a DNS
  `A` record pointing at the router's WAN address. Let's Encrypt verifies that
  domain by fetching `http://vpn.example.com/.well-known/acme-challenge/...` on
  **port 80**, which the router forwards to the Pi.
* umbralink itself **serves the ACME challenge on port 80** (in-process, via
  certmagic) - but **only while an issuance attempt is in flight**: the :80
  listener is opened for the few seconds it waits for the validator's fetch,
  then closed again. There is no other web server on port 80 - a non-challenge
  HTTP request that reaches the listener gets a 404, and outside the issuance
  window the port simply refuses connections. So "port 80" is only useful to
  Let's Encrypt (and to scanners who learn nothing).
* umbralink clients connect to `https://vpn.example.com:8443` using the join
  path / default path and sign in with their per-client **hybrid post-quantum
  key** (composite Ed25519 + ML-DSA-65). A
  random internet visitor who reaches port 8443 cannot do anything: the QUIC
  connection is TLS 1.3, and without a registered key the connection is
  rejected (or, on the join path, recorded as a pending join request that
  needs admin approval in the web UI).

> **Note:** HTTP/3 rides on **QUIC over UDP**. The router *must* forward
> **8443/udp**. The umbralink server opens **no TCP socket** on 8443 (quic-go's
> HTTP/3 server is UDP-only), so forwarding 8443/tcp is optional and currently
> a no-op - harmless, and it's there in case a TCP fallback is ever added.

---

## 2. Prerequisites

1. Diet-PI installed and booted on the Pi (Debian-based, `apt` available).
2. A **domain name** you control, e.g. `vpn.example.com`, with a DNS `A`
   record pointing to your router's **public IP**. (For dynamic IPs, use a
   DDNS client on the Pi or router so the record stays current.)
   * Let's Encrypt will not issue for a single host name (`example.com` is
     fine, `vpn` alone is not).
3. Router access to configure port forwarding.
4. LAN is `192.168.1.0/24` (adjust the ufw rules below if yours differs).

---

## 3. Router configuration

In the router admin UI:

1. **Port forward 80/tcp** → `192.168.1.X:80` (the Pi's LAN IP).
2. **Port forward 8443/udp** → `192.168.1.X:8443` (required).
3. **Port forward 8443/tcp** → `192.168.1.X:8443` (optional, no-op - the server has no TCP listener).
4. **Do NOT forward port 22.** SSH stays LAN-only via ufw.
5. Give the Pi a **stable LAN address** so the forwards keep working:
   * easiest: a DHCP reservation for the Pi's MAC in the router, or
   * static IP on the Pi (see §4.2).

Also make sure the router's own firewall does not block inbound UDP (many
consumer routers have a "game console / P2P" port-range limit - 8443 may need
to be allowed explicitly in some WAN firewalls, e.g. Fritz!Box
*"Access Restrictions"*).

---

## 4. Prepare Diet-PI

### 4.1 Base system

```sh
sudo apt update
sudo apt full-upgrade
sudo apt install -y build-essential    # only if you build from source
```

### 4.2 Stable LAN address (pick one)

**Option A – DHCP reservation (recommended):** set in the router.

**Option B – static IP in Diet-PI** (Debian ifupdown config). Edit
`/etc/network/interfaces`:

```
auto eth0
iface eth0 inet static
    address 192.168.1.20
    netmask 255.255.255.0
    gateway 192.168.1.1
    dns-nameservers 192.168.1.1
```

then `sudo systemctl restart networking`. (Adjust interface name -
`eth0`/`wlan0`/`enX` - to match `ip a` output.)

### 4.3 Create the service user

umbralink runs as an unprivileged user with a systemd **user** service.

```sh
sudo useradd --create-home --shell /usr/sbin/nologin umbralink
```

---

## 5. Install umbralink

Build the headless (GUI-less, pure-Go) binary - this is exactly what a
homeserver wants:

```sh
# on the Pi (or any machine), in the umbralink repo:
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 \
  go build -tags nogui -o umbralink ./cmd/umbralink
```

(Or copy a prebuilt arm64 `nogui` artifact from `./build/build.sh --no-gui` /
`./dist/`.) Transfer it to the Pi if you built elsewhere, then install it:

```sh
# Stage in the SSH user's home, not /tmp: /tmp is world-writable, so a
# predictable name there can be pre-planted as a symlink by another local
# user (setup.sh avoids it with mktemp); the home directory is private,
# so a fixed name in it is safe. (Delete the staged copy after install.)
scp -O ./dist/umbralink-linux-arm64 dietpi@server:umbralink.upload
```

```sh
sudo -u umbralink bash -c '
  umdir=/home/umbralink
  mkdir -p "$umdir/.local/bin" "$umdir/.local/state/umbralink"
  install -m 0755 /home/dietpi/umbralink.upload "$umdir/.local/bin/umbralink"
'
sudo -u umbralink /home/umbralink/.local/bin/umbralink --help
```

Paths used below:

| What                    | Where                                             |
|-------------------------|---------------------------------------------------|
| binary                  | `~umbralink/.local/bin/umbralink`                 |
| configuration file      | `~umbralink/.local/state/umbralink/configuration.yml` |
| Let's Encrypt assets    | `~umbralink/.local/state/umbralink/certmagic/`    |
| join-requests store     | `~umbralink/.local/state/umbralink/join-requests.json` |
| web UI password (SHA‑256 hash) | `~umbralink/.local/state/umbralink/server-webui-secret.txt` |

---

## 6. Create the configuration

Generate the starter config. It mints the 16-character **join token** and
writes it into the config file, **and** generates the web UI password file
*next to the config file*, printing the password **once** (only its SHA‑256
hash is stored - save the printed password):

```sh
sudo -u umbralink /home/umbralink/.local/bin/umbralink server init \
  -config /home/umbralink/.local/state/umbralink/configuration.yml \
  -listen 0.0.0.0:8443
```

Edit `/home/umbralink/.local/state/umbralink/configuration.yml` (`server
init` already wrote everything except the `tls:` block and the server
name). It should then look like:

```yaml
server:
  name: umbralink-home            # must match ^[a-z0-9][a-z0-9-]{0,62}$
  listen: 0.0.0.0:8443            # HTTP/3 (QUIC) + ACME share this config dir
  subnet: 127.0.42.0/24           # loopback subnet; peers get IPs in here
  local-ip: 127.0.42.1            # IP of *this server* inside the subnet
  key-expiry: 90d                 # drop client keys older than this
  join-path: <token already written by 'server init'>
  tls:
    acme-domain: vpn.example.com  # your real public domain
    acme-email: admin@example.com
    acme-http-port: 80            # serve the Let's Encrypt HTTP-01 challenge
  # max-sessions: 512             # optional cap on concurrent clients

clients: []
# services:
#   - name: web
#     owner: umbralink-home       # "server" name, or a client name
#     ports:
#       - port: 8000
#         protocol: tcp
#     access: all
```

Notes:

* `acme-domain`/`acme-email`/`acme-http-port` are mutually exclusive with
  `self-signed` and `cert`/`key` - don't set both.
* The cert is issued **at startup** and **automatically renewed** in the
  background. Issuance failure refuses startup (no self-signed fallback), but
  the process does *not* exit - it retries in-process every 30 s until
  DNS/forwarding is fixed. The unit's `Restart=on-failure` (below) only covers
  actual crashes.
* Config reloads are watched: editing a **valid** file applies it live, no
  restart needed (changing `listen`/TLS needs a restart - the web UI marks
  those fields as restart-required).
* Clients can be added later either via
  `umbralink server client add -name <n> -ip 127.0.42.2 -key <pubkey>` or by
  letting a client request a join (see §9).

Set the web UI password (basic-auth secret. Keep it private). The
`webui-secret` command generates a 64-character random password, prints it
**once** to the console, and stores only its SHA‑256 hash in the secret file
(0600) - the plaintext password never lives on disk:

```sh
sudo -u umbralink bash -c '
  cd /home/umbralink/.local/state/umbralink
  /home/umbralink/.local/bin/umbralink server webui-secret
'
# prints, e.g.:
#   Web UI password (shown once - store it safely):
#     <64 random characters>
#   SHA-256 hash written to server-webui-secret.txt (0600)
```

Save the printed password - it is shown only once. The server re-reads the
file per request, so running the command again (answer `y` to the overwrite
prompt) changes the password at any time without a restart.

The web UI listens on `127.0.0.1:7243` only (loopback), so from the LAN you
reach it over an SSH tunnel **started on the LAN box**:
`ssh -L 7243:127.0.0.1:7243 umbralink@192.168.1.X`
→ `http://127.0.0.1:7243` (basic auth with the secret above). Any SSH user
works - the tunnel only needs a live session. Notes:

* Use **`-L` (local forward)**: bind `127.0.0.1:7243` on *your* box and reach
  the Pi's loopback. **`-R` is the opposite direction** - it binds `127.0.0.1:7243`
  *on the Pi* (which the web UI already occupies, so the forward fails with
  `remote port forwarding failed`) and would expose *your* box's port 7243 to
  the Pi.
* If the tunnel prints `channel N: open failed: connect failed: Connection
  refused`, the tunnel itself is working - nothing is listening on
  `127.0.0.1:7243` **on the Pi**. The web UI comes up as soon as the service
  starts (even before the certificate is issued), so "refused" means the
  service is not running (or the web UI is disabled / failed to bind): check
  `systemctl --user status umbralink` and `ss -tlnp | grep 7243` on the Pi.
* The web UI's **Logs** tab shows the most recent server output (kept in
  memory), including the Let's Encrypt issuance retries - useful when
  diagnosing why the certificate has not been issued yet.

---

## 7. systemd user service

### 7.1 Enable lingering

A *user* service normally only runs while the user has a login session.
Lingering makes systemd start it at boot.

`loginctl` talks to `systemd-logind` over the **system D-Bus**, so it needs
`dbus` installed and running. A minimal DietPi install may not have it at
all - if `loginctl` fails with `Failed to connect to system scope bus via
local transport`, or the dbus units are missing entirely
(`Unit dbus.service does not exist` - the unit files ship in the
`dbus-daemon` package, which a minimal DietPi image may lack), install and
start it first:

```sh
sudo apt install -y dbus-daemon dbus    # the unit ships in dbus-daemon
sudo systemctl daemon-reload            # register the new unit files
sudo systemctl start dbus               # start the bus now
ls -l /run/dbus/system_bus_socket       # must exist
sudo loginctl enable-linger umbralink
# verify: sudo loginctl show-user umbralink | grep Linger  ->  Linger=yes
```

Note: on modern Debian/systemd, `systemctl enable dbus` prints
`The unit files have no installation config ... not meant to be enabled`.
That is **not an error**: the system bus is socket-activated -
`dbus.socket` (enabled by default, `WantedBy=sockets.target`) keeps the
socket and starts `dbus.service` on demand, so nothing needs to be
*enabled* for the bus to work. Only `start` matters here. The
`system_bus_socket` file above is the success criterion.

If `loginctl` now fails with
`Unit dbus-org.freedesktop.login1.service failed to load properly ...
File exists`, the bus is up but **`systemd-logind` is not running**:
DietPi masks it on minimal/headless images, and D-Bus activation of
`org.freedesktop.login1` then fails with `File exists`. Unmask and start
it (this also fixes the same `File exists` noise from `reboot`/`wall` on
DietPi):

```sh
sudo systemctl unmask systemd-logind.service
sudo systemctl enable --now systemd-logind.service
sudo loginctl enable-linger umbralink
# verify: sudo loginctl show-user umbralink | grep Linger  ->  Linger=yes
```

A minimal DietPi image also often lacks **`libpam-systemd`** - the PAM
module that creates `/run/user/<uid>` and sets `XDG_RUNTIME_DIR`. That
doesn't matter yet, but if the §7.3 sanity check shows
`user@$umuid.service` as `failed`, that's the missing piece (see the
`failed` note there).

### 7.2 Unit file

`sudo -u umbralink nano /home/umbralink/.config/systemd/user/umbralink.service`:

```ini
[Unit]
Description=umbralink homeserver (WebTransport/HTTP3 over QUIC + Let's Encrypt)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
# %h = the service user's home directory; StateDirectory=umbralink resolves
# to /home/umbralink/.local/state/umbralink (created with correct ownership).
WorkingDirectory=%h/.local/state/umbralink
StateDirectory=umbralink
ExecStart=%h/.local/bin/umbralink server \
  -config %h/.local/state/umbralink/configuration.yml \
  -webui 127.0.0.1:7243
Restart=on-failure
RestartSec=5
# --- logging: append to a file instead of the user journal -----------------
# User-unit logs normally go to that user's journal, which is only readable
# by members of `adm`/`systemd-journal` (and on a minimal image the user
# journal may not exist at all - logs simply vanish). Appending to a file
# keeps the service's whole lifecycle (ACME attempts, bind errors, reloads)
# inspectable:  sudo tail -f %h/.local/state/umbralink/umbralink.log
StandardOutput=append:%h/.local/state/umbralink/umbralink.log
StandardError=inherit
# The log file contains the join token; keep files the service creates
# (log, secrets) private instead of the default 0644:
UMask=0077

# --- port 80 (Let's Encrypt HTTP-01) without running as root -------------
# CAP_NET_BIND_SERVICE lets an unprivileged process bind ports < 1024.
# NOTE: the capability path is not usable on every box - a systemd user
# manager without the capability cannot raise it into the service's ambient
# set (systemd refuses the unit with exit status 218/CAPABILITIES). The
# reliable mechanism is net.ipv4.ip_unprivileged_port_start=<acme port>,
# which the installer applies (step 10, §7.4). Do not re-add PrivateTmp:
# on at least one kernel it made the ACME challenge listener's :80 bind
# fail with EACCES while a plain-shell bind succeeded.
AmbientCapabilities=CAP_NET_BIND_SERVICE
CapabilityBoundingSet=CAP_NET_BIND_SERVICE

# --- hardening (recommended) ---------------------------------------------
NoNewPrivileges=yes
ProtectSystem=full
ProtectHome=read-only
ReadWritePaths=%h/.local/state/umbralink

[Install]
WantedBy=default.target
```

Why `AmbientCapabilities=CAP_NET_BIND_SERVICE`: umbralink binds `0.0.0.0:8443`
(fine unprivileged) **and** `0.0.0.0:80` for the ACME challenge - the latter
only while an issuance/renewal attempt waits for the validator's fetch (see
above), but binding it still requires root. The ambient capability grants
exactly that right and nothing else. (It works for a plain binary: on execve
the kernel sets the process's *effective* capability set to its ambient set,
so no setcap on the file is needed.)

**Why the installer still applies a sysctl on top of the capability:** the
capability path is not usable on every box. A systemd *user* manager only
grants what is in its own permitted set, and on some kernel/systemd
combinations (observed: `6.18.60+rpt-rpi-v8` + systemd 257) it cannot raise
`CAP_NET_BIND_SERVICE` into a user service's ambient set - systemd refuses
the unit with exit status `218/CAPABILITIES`, and the service (or its
port-80 bind) fails no matter what the unit says on paper. `setup.sh`
therefore always applies the §7.4 sysctl for `acme-http-port` below 1024, so
issuance and renewal work either way. The trade-off - any local user on the
box can then bind port 80 - is accepted on a single-purpose homeserver. The
sysctl also keeps working across kernel updates that would keep breaking the
capability path.

And `PrivateTmp=yes` is deliberately **absent** from the unit: in the same
environment it made the ACME challenge listener's `bind(0.0.0.0: 80)` fail
with `EACCES` while a plain-shell bind succeeded. The bisection that found
it (transient user units, hardening added one directive at a time): no
hardening → bind ok, `NoNewPrivileges` → ok, `NoNewPrivileges` +
`PrivateTmp` → `EACCES`.

### 7.3 Start it

`systemctl --user` finds a user's bus via `$XDG_RUNTIME_DIR`
(→ `/run/user/<uid>/systemd/private`), and `sudo -u <user>` does **not**
set it. umbralink's user instance is already running (lingering started
it); set the variable explicitly for each command:

```sh
umuid=$(id -u umbralink)
systemctl is-active user@$umuid.service      # expect: active
sudo -u umbralink XDG_RUNTIME_DIR=/run/user/$umuid systemctl --user daemon-reload
sudo -u umbralink XDG_RUNTIME_DIR=/run/user/$umuid systemctl --user enable --now umbralink.service
sudo -u umbralink XDG_RUNTIME_DIR=/run/user/$umuid systemctl --user status umbralink.service
# logs (the unit appends to a file - see §7.2):
sudo tail -f /home/umbralink/.local/state/umbralink/umbralink.log
```

If the connect still fails (`$XDG_RUNTIME_DIR not defined` or
`Failed to connect to user scope bus`), umbralink's user manager isn't
running: `sudo systemctl start user@$umuid.service` (and check
`Linger=yes` from §7.1 so it comes back at boot).

> **Use the `sudo -u umbralink XDG_RUNTIME_DIR=…` form - not
> `systemctl --user --machine=umbralink@.host`.** `--machine=user@.host` is
> systemd's "machine transport": it doesn't dial the user bus directly but
> asks the *system* manager to start a transient session for the target user
> (`systemd-run -M .host ... -pUser=umbralink systemd-stdio-bridge`), and that
> privileged system-scope spawn is denied to a non-root caller -
> `Failed to connect to system scope bus via machine transport: Permission
> denied` - even when run *as* umbralink. Setting `XDG_RUNTIME_DIR` dials
> `/run/user/<uid>/bus` directly and always works.

If `systemctl is-active user@$umuid.service` reports **`failed`**, the
manager started and died - see why with
`sudo journalctl -xeu user@$umuid.service`. The usual cause on a minimal
DietPi image is the missing **`libpam-systemd`** package: the manager
opens a `systemd-user` PAM session, and it is `pam_systemd.so` that
creates `/run/user/<uid>` and sets `XDG_RUNTIME_DIR` for it. Without the
module the journal shows `PAM unable to dlopen(pam_systemd.so)` followed
by `Trying to run as user instance, but $XDG_RUNTIME_DIR is not set`,
and the manager exits 1:

```sh
sudo apt install -y libpam-systemd
sudo systemctl start user@$umuid.service
ls -ld /run/user/$umuid                     # now exists, owned by umbralink
```

(If the journal instead points at the runtime dir itself being missing -
e.g. linger enabled at runtime before the user ever had a login
session - create it first: `sudo mkdir -p -m 0700 -o umbralink
/run/user/$umuid`, then start.)

You should see:

```
umbralink server starting on https://0.0.0.0:8443/umbralink (WebTransport over QUIC/TLS 1.3)
Server name "umbralink-home", 0 configured client(s). Let's Encrypt certificate for vpn.example.com (issued at startup)
Join endpoint for unregistered clients: https://<server-host-or-ip>:8443/umbralink/<token> (approve them in the web UI)
Web UI: http://127.0.0.1:7243 (a password is required; create one with "umbralink server webui-secret" if it is not configured)
```

If the cert isn't issued yet (DNS not propagated, forward missing), you'll see
`acme: certificate issuance for vpn.example.com failed: ... (retrying in 30s)`
repeating. **Startup order matters**: the web UI on `:7243` starts *first*,
so it is reachable (via the SSH tunnel) even while issuance is failing - and
its **Logs** tab shows the retry lines live. The `:8443` QUIC endpoint comes
up *after* the certificate is issued: while issuance is failing the process
stays `active (running)` (it retries in-process every 30 s rather than
exiting) but **nothing listens on `:8443`** - no self-signed fallback, by
design. Consequently:

* `systemctl --user status` saying "active" does **not** mean the `:8443`
  endpoint is up. `ss -ulpn | grep 8443` (QUIC) and
  `ss -tlnp | grep 7243` (web UI) do.
* The CLI banner line `Web UI: http://127.0.0.1:7243` is printed
  unconditionally before startup blocks - it is documentation, not a status
  report. Don't treat it as proof the listener is up.

Verify port 80 from the Pi - **right after a (re)start, while an issuance
attempt is in flight** (the :80 listener is ephemeral; §10.4):

```sh
curl -sS -o /dev/null -w '%{http_code}\n' http://127.0.0.1/      # -> 404
# the ACME challenge path exists only while LE is probing:
curl -sS http://127.0.0.1/.well-known/acme-challenge/probe -o /dev/null -w '%{http_code}\n'  # -> 404
```

A 404 (not `connection refused`) proves the ACME HTTP listener owns port 80.
Once issuance has succeeded, the listener is closed again - in steady state
these probes get *connection refused*, which is correct.

### 7.4 Port 80 without root (the sysctl)

`setup.sh` always applies this for `acme-http-port` below 1024 (step 10), in
addition to the unit's capability (§7.2):

```sh
sudo sh -c 'printf "# umbralink ACME HTTP-01 binds :80 without the (unreliable) CAP_NET_BIND_SERVICE path\nnet.ipv4.ip_unprivileged_port_start=80\n" > /etc/sysctl.d/90-acme-port80.conf'
sudo sysctl -p /etc/sysctl.d/90-acme-port80.conf
```

Verify: `sysctl net.ipv4.ip_unprivileged_port_start` → `80`, and a bind test
as the service user **without** the capability (this is the exact operation
the ACME listener performs):

```sh
sudo -u umbralink python3 -c 'import socket; socket.socket().bind(("0.0.0.0", 80)); print("bind ok")'
```

---

## 8. Install and configure ufw

### 8.1 Install

```sh
sudo apt install -y ufw
```

### 8.2 Configure

```sh
# Base policy: deny everything in, allow our own outgoing traffic (with its replies).
sudo ufw default deny incoming
sudo ufw default allow outgoing

# Let's Encrypt challenge - port 80 serves ONLY the ACME HTTP-01 endpoint;
# everything else on it 404s, so there is nothing exploitable here.
sudo ufw allow 80/tcp

# The umbralink HTTP/3 endpoint: QUIC is UDP (required). The TCP line is
# optional - umbralink opens no TCP socket on 8443, so it currently just
# permits traffic nothing is listening for.
sudo ufw allow 8443/udp
sudo ufw allow 8443/tcp

# SSH: LAN only (192.168.1.0/24). Not forwarded by the router AND not
# open to the internet by ufw.
sudo ufw allow from 192.168.1.0/24 to any port 22 proto tcp

# (Optional) rate-limit brute-force SSH from the LAN too:
# sudo ufw limit from 192.168.1.0/24 to any port 22 proto tcp
```

ufw applies the same rules to IPv6 by default (`IPV6=yes` in
`/etc/default/ufw`), so a public IPv6 address on the Pi is covered too.

### 8.3 Enable and verify

```sh
sudo ufw enable
sudo ufw status verbose
```

Expected output (v6 lines omitted):

```
Status: active

To                         Action      From
--                         ------      ----
80/tcp                     ALLOW IN    Anywhere
8443/udp                   ALLOW IN    Anywhere
8443/tcp                   ALLOW IN    Anywhere
22/tcp                     ALLOW IN    192.168.1.0/24
```

Double-check you haven't locked yourself out: from a **LAN** machine,
`ssh user@192.168.1.X` must still work; from the **internet**, port 22 must
be closed (e.g. `nc -vz <public-ip> 22` → refused/timeout).

### 8.4 What this achieves

| Port / proto | From internet                | From LAN (192.168.1.0/24) |
|--------------|------------------------------|-----------------------------|
| 80/tcp       | open - but only the ACME HTTP-01 challenge path answers; no cleartext service exists on it | same |
| 8443/udp     | open - TLS 1.3/QUIC; anonymous visitors can't authenticate (hybrid Ed25519 + ML-DSA-65 keys), join path requires admin approval | same |
| 8443/tcp     | open - but no-op (no TCP listener on the server) | same |
| 22/tcp       | **denied**                   | **allowed** |
| everything else | denied                    | denied (but established outbound replies pass) |

Because the router also only forwards 80/8443, and ufw denies everything else,
the Pi exposes exactly three ports and nothing on it is reachable in the clear.

### 8.5 A second firewall on the same box

If an unrelated deployment installed its own nftables ruleset with an input
chain at `policy drop` (seen in the wild: the "pi-switch" deye-bot
deployment's `/etc/nftables/dstb.nft`, re-applied from `/etc/nftables.conf`
which starts with `flush ruleset`), it drops WAN packets **before** the ufw
tables see them. ufw then shows `Status: active` while the box is still
unreachable from the internet, and Let's Encrypt fails with
`Timeout during connect (likely firewall problem)`. Spot it with:

```sh
sudo nft list ruleset | grep -B2 'policy drop'    # any non-ufw input chain?
```

`setup.sh` handles this automatically: it detects such a ruleset (step 11)
and adds the umbralink ports to its input chains - live (`nft insert
rule`) and in the ruleset file (nft dry-run checked, backup kept in
`/root`). By hand: add `tcp dport 80 accept`, `tcp dport 8443 accept`,
`udp dport 8443 accept` to the offending input chain(s). Prefer
`nft insert rule <table> <chain> …` for the live ruleset plus editing the
ruleset file for persistence - a plain `nft -f <conf>` whose file starts
with `flush ruleset` **wipes the ufw tables too**, so re-run
`ufw --force enable` afterwards.

---

## 9. Connect a client

On a client machine (or this same Pi for a quick test):

```sh
umbralink keygen -name phone -password x -out phone.json
# prints:  Public key: <umbralink-key-v1:ed25519+ml-dsa-65:… token>
#          Key fingerprint / Key ID
# Note: an existing phone.json is never overwritten silently - re-run with
# -force (or answer yes to the prompt) to back it up to phone.json.bak-…
# and replace it.
```

**Option A - pre-register the key:**

```sh
sudo -u umbralink /home/umbralink/.local/bin/umbralink server client add \
  -name phone -ip 127.0.42.2 -key <public key token printed by keygen> \
  -config /home/umbralink/.local/state/umbralink/configuration.yml
```

**Option B - self-serve join:** point the client at the join endpoint
`https://vpn.example.com/umbralink/<token>` (from `server init` output / web
UI). The client connects, signs its key, and the server records a **join
request**. The client prints `awaiting admin approval: key-id XXX` and exits.
Approve it in the web UI (it keeps the claimed name + key and auto-assigns
the next free local IP).

Then start the client against `https://vpn.example.com:8443` and, once
connected, dial peers via their `127.0.42.x` loopback IPs (e.g.
`curl http://127.0.42.1:8000/` for a server-owned service).

---

## 10. End-to-end verification checklist

1. **From the Pi:**
   ```sh
   sudo -u umbralink XDG_RUNTIME_DIR=/run/user/$(id -u umbralink) \
     systemctl --user status umbralink   # active, running
   ss -ulpn | grep 8443    # QUIC socket bound (UDP - the only socket on :8443)
   ss -tlnp | grep 7243    # web UI bound (comes up with the service, before the cert is issued - §7.3)
   # :80 exists only during an issuance attempt (a few seconds, §10.4):
   ss -tlnp | grep ':80 '  # visible while LE validates; nothing in steady state
   ```
2. **Certificate issued:** the unit's log (§7.2) shows
   `Let's Encrypt certificate for <domain>: valid until <date>, …` and **no**
   repeated `certificate issuance ... failed` lines. (Don't probe `:8443`
   with a TCP tool - see 3.)
3. **From outside (e.g. another network):**
   * The `:8443` endpoint is **QUIC/UDP only** - quic-go's HTTP/3 server opens
     no TCP socket, so `curl https://…:8443`, `openssl s_client -connect
     …:8443`, and friends get *connection refused*; that is correct, not a
     failure. Verify the UDP path with a probe (`nc -u -v <public-ip> 8443`) -
     but the real proof is the next step.
   * From a phone **off the home network**, start a umbralink client against
     `https://vpn.example.com:8443` and confirm it connects. A client that
     connects has validated the server's Let's Encrypt certificate (clients
     verify server TLS), so this single check proves both issuance and the
     WAN path.
4. **LE reachability:** after the first issuance succeeded, the cert renews
   itself automatically (~every 60 days, in-process). To re-verify that an
   *external* ACME check on port 80 works, restart the service after deleting
   `~umbralink/.local/state/umbralink/certmagic` - issuance will repeat
   (mind Let's Encrypt's rate limits: a few per week is fine). The :80
   listener is **ephemeral**: certmagic binds it only for the few seconds it
   waits for the validator's fetch, then closes it - in steady state nothing
   listens on :80, so a probe at an arbitrary moment gets *connection
   refused*, which is correct, not a failure. Catch the window right after a
   (re)start (or poll in a loop): from outside,
   `curl -v http://<public-ip>/.well-known/acme-challenge/probe` must return
   **404** (certmagic's challenge handler is up - the forward is intact).
5. **Firewall:** `ufw status verbose` matches §8.3. `nc -vz <public-ip> 22`
   fails. `nc -vzu <public-ip> 8443` reaches the Pi.

---

## 11. Troubleshooting

| Symptom | Cause / fix |
|---------|-------------|
| Service loop-restarting, log: `acme: certificate issuance ... failed` | DNS `A` record doesn't resolve to your WAN IP yet, or router port forward 80 → Pi is missing/wrong. Verify with `dig +short vpn.example.com` from outside and `curl -v http://<public-ip>/` - but the Pi only answers on :80 **during an issuance attempt** (a few seconds every ~30 s; §10), so poll in a loop and look for the 404. Connection-refused at a random moment is normal. Note: the server keeps retrying in-process every 30 s - once fixed, it self-heals without any restart. |
| LE authorizations keep failing (404 / wrong body) even though port 80 *is* reachable from outside | Something **else** is already listening on :80 (a leftover `python3 -m http.server 80`, a web server, …). certmagic then *silently assumes* the existing listener serves the challenge, so the validator gets that server's 404 instead of the token. `ss -tlnp | grep ':80 '` and kill the squatter. |
| LE `HTTP 429 ... rateLimited - too many failed authorizations (5)` | Capped because HTTP-01 kept failing (any of the rows above): LE allows only 5 failed auths/identifier/hour and un-caps as the oldest age out (the "retry after" time in the log). Fix reachability **first** - DNS / 80 forward / ufw / `acme-http-port: 80` - then let the window clear or `stop`/`start` the service. The 30 s retries self-clear while capped, but no cert issues until a validator can actually reach `http://<domain>/.well-known/acme-challenge/` on port 80. While capped, the service is `active (running)` with **no** :8443 and **no** :80 (a rejected `new-order` never brings up the challenge listener) - that's normal, not a hang. |
| Service runs but no cert ever issues and nothing shows in `journalctl` | User-unit logs may be unreadable or missing entirely (§7.2) - read the file the unit appends to: `sudo tail -f /home/umbralink/.local/state/umbralink/umbralink.log`. Every 30 s retry cycle logs its exact ACME outcome there (429 + retry-after, `served key authentication` lines while a validator is fetching, bind errors, …). The web UI's **Logs** tab shows the same recent lines (in memory) - handy when you already have the tunnel open. |
| Log: `caching certificate: open …: permission denied` (every 30 s, issuance otherwise fine) | The certmagic cache was written **root**-owned - e.g. you ran `umbralink server` manually with `sudo` (as root, :80 binds fine without the capability, which makes a tempting one-off test). Fix ownership and restart: `sudo chown -R umbralink:umbralink /home/umbralink/.local/state/umbralink`, then `$SCTL restart umbralink`. **Prevent it:** never run the *live* config as root - do manual test runs as the service user (`sudo -u umbralink ...`). If you must test as root, point `-config` at a *different* path: the certmagic cache lives under the config file's directory (`<config dir>/certmagic`), so a separate config file isolates any root-written cache from the live state dir. |
| `ssh -L 7243:127.0.0.1:7243` prints `channel N: open failed: connect failed: Connection refused` | The tunnel is working - nothing listens on `127.0.0.1:7243` **on the Pi**. The web UI comes up as soon as the service starts (even before the cert is issued), so "refused" means the service is not running, or the web UI is disabled / failed to bind: `systemctl --user status umbralink` + `ss -tlnp | grep 7243` on the Pi. (And check you used `-L`, not `-R` - see §6.) |
| `bind: permission denied` on port 80 | The **running process** lacks `CAP_NET_BIND_SERVICE` (a unit that's right on paper but never `daemon-reload`ed is the classic miss). Check the live process: `grep CapEff /proc/$(pgrep -u umbralink -f 'umbralink server')/status` must show `cap_net_bind_service` (bit `0x400`). If not: let `SCTL='sudo -u umbralink XDG_RUNTIME_DIR=/run/user/$(id -u umbralink) systemctl --user'`. Confirm `$SCTL cat umbralink` has `AmbientCapabilities=CAP_NET_BIND_SERVICE`, then `$SCTL daemon-reload && $SCTL restart umbralink`. **If the process already has the capability (CapEff `0x400`) and still gets EACCES**, the capability path is broken on this kernel/systemd combo (§7.2): apply the §7.4 sysctl, make sure the unit has **no** `PrivateTmp=yes` (it breaks the :80 bind on at least one kernel), and restart. |
| Works on LAN, client times out over the internet | **UDP** forward 8443 missing or blocked by the router's WAN firewall; QUIC/HTTP3 needs `8443/udp`. Test with a UDP probe (e.g. https://canyouseeme.org is TCP-only - use `nc -u` / a QUIC test). Some routers cap forwarded-port ranges - raise it. |
| `ufw` not blocking anything | It may have been enabled before the rules; `ufw status verbose` shows what's active. Re-enable after edits: `sudo ufw disable && sudo ufw enable`. |
| `ufw` ends up `Status: inactive` - often found only after a package upgrade or reinstall | The enable state lives in the `ENABLED=yes` line of `/etc/ufw/ufw.conf` (not `/etc/default/ufw`, which only holds the default policies). Reinstalling or upgrading the `ufw` package resets `ufw.conf` to stock content (`ENABLED=no`), and the (already boot-enabled) `ufw-init` unit then starts and silently exits without applying the firewall. Fix: `sudo ufw --force enable` - the unit stays enabled, so it survives reboots afterwards. `setup.sh` (step 11) re-establishes this state on every run. |
| LE `HTTP 400 … connection - <ip>: Fetching http://<domain>/.well-known/acme-challenge/…: Timeout during connect (likely firewall problem)` while the domain resolves and the router forwards :80 | A **second local firewall** is dropping the validator's packets - ufw can be fully active at the same time: an nftables ruleset from another deployment with an input chain at `policy drop` (§8.5). `sudo nft list ruleset` and allow `:80`/`:8443` in the offending input chain(s); `setup.sh` (step 11) does this automatically. |
| Locked out of SSH | From the router, forward port 22 to the Pi *temporarily* (or use console), fix the rule: `sudo ufw delete allow 22/tcp` / re-add with the `from 192.168.1.0/24` source. |
| Web UI answers 503 | `server-webui-secret.txt` is missing at *request* time (e.g. deleted while running) - expected security behaviour. Create it (§6). If it is missing at *startup* the UI simply never starts (nothing listens on 7243 - connection refused, not 503). The UI binds `127.0.0.1:7243`, so it's only ever exposed via your SSH tunnel. |
| Client prints `awaiting admin approval: key-id XXX` | That key isn't registered yet - approve it in the web UI or add it with `server client add`. Join requests expire after 30 days (`join-request-expiry`). |
| Old client keys suddenly dropped | `key-expiry` (default 90d) kicked them out - re-run `keygen`/re-register the client. |

---

## 12. Day-2 operations (cheat sheet)

```sh
# service (talk to umbralink's user manager as umbralink - see §7.3)
sudo -u umbralink XDG_RUNTIME_DIR=/run/user/$(id -u umbralink) \
  systemctl --user {start|stop|restart|status} umbralink
sudo tail -f /home/umbralink/.local/state/umbralink/umbralink.log   # logs (unit appends here)
sudo truncate -s 0 /home/umbralink/.local/state/umbralink/umbralink.log   # rotate (safe while running)

# config (live-reloaded when valid; listen/TLS changes need a restart)
sudo -u umbralink nano /home/umbralink/.local/state/umbralink/configuration.yml

# clients
sudo -u umbralink /home/umbralink/.local/bin/umbralink server client list \
  -config /home/umbralink/.local/state/umbralink/configuration.yml
sudo -u umbralink /home/umbralink/.local/bin/umbralink server client add \
  -name <n> -ip 127.0.42.N -key <public key token from keygen> \
  -config .../configuration.yml

# web UI (from any LAN box - -L local forward, not -R; §6)
ssh -L 7243:127.0.0.1:7243 umbralink@192.168.1.X
# -> http://127.0.0.1:7243   (password = the one printed by `server webui-secret`;
#    the file holds only its SHA-256 hash)
# "Connection refused" through the tunnel = the web UI is not up on the Pi
# (service not running / webui off); check systemctl --user status + ss.
# regenerate the web UI password:
sudo -u umbralink bash -c 'cd /home/umbralink/.local/state/umbralink && \
  /home/umbralink/.local/bin/umbralink server webui-secret'

# firewall
sudo ufw status verbose
sudo ufw allow <port>/<proto>        # to open something else
```
