# Repository layout

The tree is organized as a pipeline: **source** (`cmd/`, `internal/`,
`tools/` - the Go module root) → **build** (`build/` → `dist/`) →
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
tools/                          Go build helpers (apkpatch, manifestpatch - run via `go run`) and
                                easy-fdroid-repo/ - vendored linux/amd64 binary (VERSION file) of the
                                standalone easy-fdroid-repo project that builds and signs the custom
                                F-Droid repository; updated by checksum-verified download, never built here
docs/SERVER.md                  server reference: commands, TLS, auth, join requests, web UI, config
docs/CLIENT.md                  client reference: identity, flags, keep-alive, log, cert pinning
docs/security/                  security overview (SECURITY.md) + per-mechanism step-by-step docs
docs/RELEASES.md                release workflow, signing keys, F-Droid repository setup
docs/REPO.md                    this file
docs/configuration.example.yml  fully commented config schema (kept in sync with internal/config)
AGENTS.md                       guidance for agentic/automated development
.github/workflows/README.md     GitHub-side settings the Actions pipelines need
build/                          build + setup scripts: build.sh (binaries + AppImage into ./dist),
                                build-android.sh (APK into ./dist), setup.sh / setup-android.sh
                                (toolchains into ./third_party), setup-signing-key.sh (release APK
                                signing key into ./android-signing), debug-android.sh (on-device helper)
build/assets/                   build inputs (app icon used by the Android + AppImage builds)
build/fdroid/app.json           app metadata published in the F-Droid repository index
build/android/signing/          committed public Fyne debug signing assets (--debug only)
test/local/                     end-to-end local test: server + two clients + join flow (test.sh)
deploy/docker/                  Docker image - one image, two roles (server + client via UMBRALINK_ROLE)
                                + server-/client-entrypoint.sh, compose.yml + compose.client.yml, DOCKER.md, state in data/ (server) + client-data/ (client)
deploy/homeserver/              non-Docker homeserver install (systemd): setup.sh + instructions
dist/                           build output (gitignored)
third_party/                    toolchains and caches (gitignored, populated by build/setup*.sh)
```
