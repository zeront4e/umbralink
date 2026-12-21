# Local Test Instructions

How to test umbralink on a single local machine (localhost) **without Let's
Encrypt / ACME**: one server, at least one client, real traffic through the
tunnel.

> **Automated:** `./test/local/test.sh` runs the whole scenario below
> (rebuilding `./dist` via `./build/build.sh` by default, `--no-rebuild` to
> skip it), prints PASS/FAIL checks, and leaves the server (web UI at
> http://127.0.0.1:7243/), clients, HTTP stubs and all logs running in
> `test/local/run/` for inspection. It also runs a UI/join-mechanism test:
> a third client (`client-c`, deliberately not pre-registered) connects
> through the secret join path — as a GUI window when a display is available
> (the GUI unlocks the identity non-interactively with `-password x`),
> headless otherwise, `--no-gui` to skip it —
> and is approved via the web UI: client-c's short key ID is shown in the
> GUI status bar and the Identity tab — match it against the *Key ID* column
> and click *approve* (`--auto-approve` approves it via the API instead;
> the script verifies the key was added to `configuration.yml`, so clicking
> *reject* fails the check).
> Afterwards click **Connect** again in the GUI window to see it
> authenticate. `./test/local/test.sh --stop`
> stops the scenario; `--stop-after` makes the script stop everything
> automatically when it finishes.
>
> All commands in this file run from the **repo root**.
>
> **Requirements:** `python3` (the HTTP stubs; the script preflights it),
> `curl`, and the ports `8443`, `8000`, `9001`, `9002` and `7243` free on
> `127.0.0.1`.

## TLS without ACME

ACME is only active when `server.tls.acme-domain` is set. With the default
config (no `tls` section) the server generates an **ephemeral self-signed
certificate** (valid 24 h, SANs `localhost`/`127.0.0.1`) and prints its
fingerprint at startup (on the same banner line as the server name):

```
Server name "server", 1 configured client(s). Certificate fingerprint: <base64 SHA-256>
```

The client authenticates the server either with `-insecure` (skip
verification — simplest for local testing) or with `-pin <fingerprint>`
(pinning, recommended). No CA files, no public CA, no port 80 needed.

## 1. Build

Use the regular build script — by default it builds amd64 as the unified
binary (headless server + console client + Fyne GUI) and arm64 as the
pure-Go headless build (`--gui-arch` changes which archs attempt the GUI
build, and a target without a C toolchain falls back to headless):

```sh
./build/build.sh                 # -> dist/umbralink-linux-amd64, dist/umbralink-linux-arm64
./build/build.sh --no-gui        # pure-Go headless binaries only (no Fyne/CGO)
```

Symlink the binary for your host architecture as `umbralink` so the commands
below can just call it:

```sh
ln -s dist/umbralink-linux-amd64 umbralink   # or umbralink-linux-arm64 on an arm64 host
```

(The `umbralink client` commands below use `-headless`: on a unified binary it
selects the console client instead of opening the Fyne GUI, on the headless
fallback it is the only mode — harmless either way.)

## 2. Create a client identity

```sh
umbralink keygen -name client-a -password x -out client-a.json
```

Copy the printed `Public key: <base64>`.

## 3. Create the server config and register the client

```sh
umbralink server init -config configuration.yml                 # writes starter config (no ACME by default)
umbralink server client add -name client-a -ip 127.0.42.2 -key <base64 public key> -config configuration.yml
umbralink server client list -config configuration.yml          # sanity check
```

## 4. Add a service to tunnel (optional but recommended)

Append to `configuration.yml` a service owned by the server; the owning
process must listen on `127.0.0.1:<port>` locally. Any HTTP stub works, e.g.:

```sh
python3 -c '
import http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = b"SERVER-HTTP-OK\n"
        self.send_response(200); self.send_header("Content-Length", str(len(body))); self.end_headers(); self.wfile.write(body)
    def log_message(self, *a): pass
http.server.HTTPServer(("127.0.0.1", 8000), H).serve_forever()'
```

```yaml
services:
    - name: http
      owner: server
      ports:
        - port: 8000
          protocol: tcp
```

(Empty or missing `access` means all clients; a list restricts to named clients.)

## 5. Start the server and client

```sh
umbralink server -config configuration.yml            # add -webui off to skip the admin UI (default 127.0.0.1:7243)
```

(`server init` in step 3 already created the web UI password file and printed
the password once; only run `umbralink server webui-secret` if the file is
missing or you want to rotate it — it prompts `Overwrite? [y/N]` when the
file exists.)

```sh
umbralink client -headless -host 127.0.0.1 -port 8443 -insecure -password x -identity client-a.json
```

The client prints `connected and authenticated.` plus a `--- tunnels ---`
table.

For a **client-to-client** tunnel, add a second client (`client-b`,
`127.0.42.3`) that exposes a service:

```sh
umbralink keygen -name client-b -password x -out client-b.json
umbralink server client add -name client-b -ip 127.0.42.3 -key <pubkey> -config configuration.yml
umbralink client -headless -host 127.0.0.1 -port 8443 -insecure -password x -identity client-b.json -service web:9001/tcp
```

while a stub listens on `127.0.0.1:9001` (optionally register a matching
service with `owner: client-b` in the config). The *other* client then
binds the listener for it.

## 6. Verify

```sh
curl http://127.0.42.1:8000/        # server-owned service    -> expect: SERVER-HTTP-OK
curl http://127.0.42.3:9001/        # client-to-client (a -> b) -> expect the stub body
```

Success: `curl` exit code 0 and the exact body. The server log should say
`using generated self-signed certificate; fingerprint=...` (proving no ACME
was involved) and `client "x" authenticated` for each connected client, and
each client log should show `connected and authenticated.`

Notes:

* The client IP in `curl` URLs is the **peer's** configured `local-ip`
  (server `127.0.42.1`, `client-a` `127.0.42.2`, next client `127.0.42.3`, …).
* A client only binds local listeners for services it is *permitted* to
  reach (access list). If two clients on one machine both bind the same
  `ip:port` (e.g. a service with `access: all`), the second gets a
  non-fatal `[bind error]` — restrict the access list to avoid it.
* Config changes (e.g. adding clients/services) are hot-reloaded; the file
  is only applied when fully valid.
* The admin web UI (default `http://127.0.0.1:7243`) shows live clients and
  join requests; unregistered clients can also be admitted that way via the
  join endpoint printed by `server init`. It requires the password from
  `umbralink server webui-secret` (any username) and only binds loopback.
* `-pin <fingerprint>` from the server banner can replace `-insecure` for
  pinned (still local-only) verification.
