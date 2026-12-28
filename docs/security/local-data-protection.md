# Local data protection

This covers what is stored on disk on the client and server, how the client
identity is encrypted, file permissions/ownership checks, and deployment
hardening. A local attacker running as the same user (or root) can still read
process memory and bypass local controls. This layer protects against other
local users, accidental exposure, backups, and casual file disclosure.

## Client data directory

Default location: `client.BaseDir()` = platform config root + `umbralink`
(`~/.config/umbralink` on Linux, `%AppData%\umbralink` on Windows,
`/data/data/io.umbralink/files/umbralink` on Android via
`store_root_android.go`). It can be relocated through the
`umbralink-data-dir` pointer file. `client.DataDir()` resolves it.

Files (all written atomically via temp file + rename, mode `0600`, parent
directories `0700`):

| File | Purpose | Protection |
|---|---|---|
| `identity.json` | Client name/created/public key + encrypted composite private seed | AES-256-GCM under scrypt-derived key; seed↔public key verified on unlock |
| `trust.json` | Manual peer verification pins per `(server scope, peer)` | `0600`; canonical keys/fingerprints; capped 4096 entries |
| `settings.json` | Theme, keep-alive, strict mode, log, notification preferences | `0600`; no secret keys |
| `servers.json` | Saved server entries (host/port/path/pin flags) | `0600`; contains server addresses/pins, not identity secrets |
| `myservices.json` | Client's own exposed service definitions | `0600` |
| `http-api.json` | HTTP API settings + token hashes | `0600`; only SHA-256 hashes, no plaintext tokens |
| `http-api-access.jsonl` | Bounded rotated HTTP API access log | `0600`; no bodies/query/Authorization header |
| `umbralink.log` | Bounded, retention-pruned client log history | `0600`; pruned by age/capacity |
| `shortcuts.json` | Pinned service shortcuts | `0600` |

### Data-directory ownership/permission chain

Source: `client.DataDir`/`checkPrivateDataDir` in `internal/client/store.go`,
GUI `trustedDataDir` in `internal/ui/datadir.go`.

* The default directory (if it exists) must be a directory owned by the
  current user and not group/other-writable.
* The `umbralink-data-dir` pointer file must be owned by the current user.
  A planted/foreign pointer is ignored.
* A non-default target directory (if it exists) must also be owned by the
  current user and not group/other-writable. Otherwise the pointer is ignored.
* The GUI creates the base directory `0700` before reading the pointer and
  applies the same chain. Headless/CLI callers now get the check through
  `DataDir()` itself.

## Client identity encryption (step by step)

Source: `internal/security/identity.go` (`EncryptedKey`, `EncryptPrivateKey`,
`Decrypt`, `deriveKey`), `internal/client/store.go` (`IdentityStore.Generate`,
`Unlock`, `write`).

1. `Generate` creates a composite keypair with `security.GenerateKeyPair` and
   requires a non-empty passphrase.
2. `EncryptPrivateKey` generates a random 16-byte salt and 12-byte nonce.
3. scrypt derives a 32-byte key with `N=2^17, r=8, p=1` for current files
   (`keyBlobVersion = 3`). Legacy files v1/v2 keep their own parameters
   (`N=2^15` for v1, `N=2^17` for v2).
4. AES-256-GCM seals the 64-byte composite private seed with AAD =
   `PKVPKEY1`/`PKVPKEY2`/`PKVPKEY3` magic for the blob version (preventing
   version/magic-downgrade reuse).
5. `identity.json` stores `v`, `name`, `created` (Unix seconds), `pub` token,
   base64 salt/nonce/ciphertext. The file is written atomically with `0600`.
6. `Unlock` parses/validates the JSON, rejects unsupported versions, decodes
   base64 strictly, derives the key, decrypts with AES-GCM AAD, and then:
   * rejects legacy 32-byte Ed25519 seeds with a re-key hint,
   * derives the public key from the decrypted seed and compares it with the
     stored public key token (tamper/corruption detection),
   * returns the in-memory identity (`Name`, `CreatedAt`, `PrivKey`, `PubKey`).
7. `Client` keeps the unlocked identity in memory for the process lifetime so
   reconnects do not re-prompt. CLI `-password` is discouraged/warned.
   `-password-stdin`/`UMBRALINK_PASSWORD`/prompt are available. On Android a
   native keychain path can hold the passphrase where available.

**Known limit:** `name` and `created` in `identity.json` are plaintext
metadata and are not authenticated by the AEAD (only the seed is). An attacker
with write access can rename/alter metadata. The server rejects a mismatched
name/key pair, config validation rejects duplicate public keys across clients,
and registered key expiry uses the server-recorded `created-at`, not the
client claim.

## Trust store and peer data

Source: `internal/client/trust.go`.

* `trust.json` records `Server`, `Peer`, `Fingerprint`, `Key` (canonical token),
  `VerifiedAt`, `FirstSeen`, `LastSeen`.
* Load validates every record (non-empty fields, parseable canonical key,
  fingerprint matches key), and caps new entries. Corrupt stores fail closed
  (client refuses to connect with `trustErr`).
* `Verify` pins the exact key the user compared. `Forget` removes it. Both bump
  the store `Epoch` used to reject stale in-flight pairings.
* Server scope is canonicalized to host:port (lowercase, canonical IP, trailing
  dot stripped, default port 8443) so a pin applies to equivalent spellings.

## Server data directory (next to `configuration.yml`)

| File | Purpose | Protection |
|---|---|---|
| `configuration.yml` | Server, clients, services, keys, join token | atomic write, `0600` |
| `server-webui-secret.txt` | Hex SHA-256 of the web UI password | regular non-symlink file, `0600` required; re-read per request; missing/invalid/insecure -> UI refuses/locks (fail closed) |
| `join-requests.json` | Pending join requests | `0600`, atomic/debounced, capped 256, revalidated on load |
| `service-requests.json` | Pending service configuration requests | `0600`, atomic/debounced, capped 256 |
| `http-api.json` | Server HTTP API settings + token hashes | `0600`, atomic |
| `http-api-access.jsonl(.1)` | Rotated access log | `0600`, bounded 2 MiB × 2 |
| `certmagic/` | ACME account key/certificate cache | managed by certmagic; anchored to config directory |
| `webui-password.txt` (Docker first boot) | One-time generated web UI plaintext password | `0600`, written once; admin should read and delete it |

* `server webui-secret` writes only the lowercase-hex SHA-256 of a 64-char
  random password (crypto/rand, rejection sampling) with `0600` atomic write;
  it prints the plaintext once. The server's `readWebuiSecret` ignores
  symlinks/non-regular files, files >1 KiB, and (on Unix) group/other-readable
  files, and prefers the config directory over the executable/CWD.
* `server init` writes `configuration.yml` (`0600`) and creates a web UI secret
  file (`0600`) next to it. Join token is generated with crypto/rand.
* The web UI password verifier is a fast SHA-256 hash. Use the generated
  high-entropy password (not a human-chosen one). The file is a verifier, not
  a password store.

## Android and desktop platform posture

* `cmd/umbralink/AndroidManifest.xml`: `android:allowBackup="false"`, and
  `android:usesCleartextTraffic="false"` on `<application>` - injected into
  the compiled binary manifest by `tools/manifestpatch`, because the Fyne
  CLI's binres resource table predates the attribute (writing it in the
  source manifest fails `fyne package`). Exported internal activities/service/
  receiver are protected by the signature-level
  `io.umbralink.permission.INTERNAL`; `NotificationContentProvider` is
  read-only and hash-path validated. `ShortcutLaunchActivity` validates IDs/
  paths.
* Data lives in app-private storage via `keepalive.AppDataDir()` (no `$HOME`
  on Android). Scratch files use `platform.TempDir()` (app cache), not `/tmp`.
* Linux/Windows notification caches use the user cache dir (or a per-UID temp
  fallback), not a shared world-writable path.
* Secrets are kept out of version control: `.gitignore` excludes
  `*.key/*.crt/*.pk8/*.pem/*.b64/*.der`, `/android-signing/`,
  `/fdroid-repo-signing/`, local data dirs. `.dockerignore` excludes the same
  from Docker build contexts.
* Docker `server-entrypoint.sh` hashes the generated password without a
  trailing newline (`printf '%s'`), writes the plaintext once to
  `webui-password.txt` (`0600`) instead of logs, and does not log the join
  token. The runtime CLI prints the join endpoint to stdout only when stdout
  is a terminal.

## Limitations

* Same-user/root local attackers can read the decrypted identity in memory,
  read `trust.json`/settings, or alter the app. Local controls are not a
  sandbox.
* Backups/copies of the encrypted identity can be offline brute-forced. Use a
  strong passphrase (scrypt N=2^17 raises the cost).
* Plaintext metadata (`name`, `created`, `pub`) in `identity.json` is not
  authenticated (see above).
* Legacy identity blobs (v1 `N=2^15`, v2) still unlock with their original KDF
  strength. Regenerate/re-key to move to the current parameters if needed.

## Key source files/tests

* `internal/client/store.go`, `internal/security/identity.go`,
  `internal/client/trust.go`, `internal/logbook/logbook.go`,
  `internal/httpapi/store.go`, `internal/httpapi/accesslog.go`
* `internal/server/webui.go` (`readWebuiSecret`, `webuiSecretMatches`),
  `internal/server/join.go`, `internal/server/service_requests.go`,
  `internal/config/config.go` (`writeFileAtomic`)
* `cmd/umbralink/webui_secret.go`, `cmd/umbralink/server.go`,
  `deploy/docker/server-entrypoint.sh`
* Tests: `internal/client/store_test.go`, `trust_test.go`,
  `internal/security/identity_test.go`, `regression_test.go`,
  `internal/server/webui_test.go`, `webui_logs_test.go`
