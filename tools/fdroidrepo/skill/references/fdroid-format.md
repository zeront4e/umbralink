# F-Droid repository format & client verification

Notes from reading `fdroidserver` (`index.py`, `signindex.py`, `update.py`) and
the official F-Droid client (`fdroidclient`: `RepoAdder`, `RepoV2Fetcher`,
`RepoV1Fetcher`, `IndexV2Updater`, `EntryVerifier`, `JarIndexVerifier`,
`IndexV2.kt`, `PackageV2.kt`, `IndexV1.kt`, `Mirror.kt`, `RepoUriGetter.kt`).
This is the background for what `fdroidrepo` generates.

## URL normalization (what the user types vs. what is fetched)

`RepoUriGetter.getUri`:

- `fdroidrepos://…` → `https://…`, `fdroidrepo://…` → `http://…`; no scheme →
  `https://`.
- If the path does not end in `repo`, `archive` or `fdroid` (and is not
  `…/fdroid/repo` / `…/fdroid/archive`), it appends `/fdroid` + `/repo`.
  A path ending in `/fdroid` gets `/repo` appended. Trailing slash removed.
- A `?fingerprint=<sha256>` query parameter is extracted as the expected
  signing fingerprint and removed from the URL.

The client then fetches `<normalized-url>/entry.jar` (index-v2). If that
returns 404 it falls back to `<normalized-url>/index-v1.jar`. Any other error
on v2 is **not** a fallback.

`repo.address` in the index is compared against the entered URL (trimmed of a
trailing slash) to decide "new repository" vs "mirror". Keep it equal to the
normalized URL.

## File paths

Every index file reference (`FileV2.name`, `FileV1.name`, e.g.
`/index-v2.json`, `/icons/<name>.png`, `/<apk-name>`) is resolved against the
repo URL (or mirror URL):

```kotlin
fun Mirror.getUrl(path: String): Url =
    URLBuilder(url).appendPathSegments(path.trimStart('/')).build()
```

So the value is a relative path, never an absolute URL. It must be reachable
at `<repo-url>/<path-without-leading-slash>`.

## index-v2 (modern)

Fetch order:

1. `entry.jar` — a JAR (zip) signed by the repository key containing
   `entry.json`. Client verifies the JAR signature, requires exactly one code
   signer with exactly one certificate in its chain, certificate DER ≥ 256
   bytes, and rejects `MD5-Digest` / `SHA1-Digest` manifest attributes.
2. `entry.json`:
   ```json
   {
     "timestamp": 1700000000000,
     "version": 30000,
     "index": {"name": "/index-v2.json", "sha256": "<hex>", "size": 123, "numPackages": 1},
     "diffs": {}
   }
   ```
   `diffs` maps an older timestamp → diff file; omit/empty to always send the
   full index.
3. `/index-v2.json` — downloaded (or streamed), the client checks its SHA-256
   against `entry.index.sha256` and deserializes it. Top-level `repo` and
   `packages` are both required (streaming parser accepts either order). If
   `entry.timestamp <= repo.timestamp` (previously stored) the update is
   skipped — the timestamp must strictly increase on every publish.
4. APK: downloaded from `/` + `file.name` (per version), verified against
   `file.sha256` + `file.size` and the APK's signing certificate against
   `manifest.signer.sha256`.

Shape produced (fields the client's kotlinx.serialization models require;
unknown fields are ignored, missing optional fields take defaults):

```json
{
  "repo": {
    "name": {"en-US": "Example"},
    "description": {"en-US": "…"},
    "icon": {"en-US": {"name": "/icons/pkg.png", "sha256": "…", "size": 123}},
    "address": "https://host/project/fdroid/repo",
    "timestamp": 1700000000000
  },
  "packages": {
    "pkg": {
      "metadata": {
        "name": {"en-US": "Example"},
        "summary": {"en-US": "…"},
        "description": {"en-US": "…"},
        "added": 1700000000000,
        "lastUpdated": 1700000000000,
        "license": "MIT",
        "sourceCode": "https://…",
        "issueTracker": "https://…",
        "webSite": "https://…",
        "preferredSigner": "<apk signer cert sha256 hex>",
        "categories": ["Internet"],
        "authorName": "…",
        "donate": ["https://…"],
        "icon": {"en-US": {"name": "/icons/pkg.png", "sha256": "…", "size": 123}}
      },
      "versions": {
        "<apk sha256 hex>": {
          "added": 1700000000000,
          "file": {"name": "/app-v1.2.3.apk", "sha256": "<apk sha256 hex>", "size": 43807386},
          "manifest": {
            "versionName": "1.2.3",
            "versionCode": 102039,
            "usesSdk": {"minSdkVersion": 21, "targetSdkVersion": 36},
            "signer": {"sha256": ["<case-insensitive hex>"], "hasMultipleSigners": false},
            "usesPermission": [{"name": "android.permission.INTERNET"}],
            "usesPermissionSdk23": [{"name": "…", "maxSdkVersion": 28}],
            "nativecode": ["arm64-v8a"],
            "features": [{"name": "android.hardware.camera"}]
          }
        }
      }
    }
  }
}
```

- `versions` is keyed by the APK's SHA-256 (not versionCode). Keeping older
  entries lets users install an older version; the newest `versionCode` is the
  suggested one.
- `manifest.signer.sha256` is the SHA-256 of the DER-encoded signing
  certificate — what `apksigner verify --print-certs` prints as
  `Signer #1 certificate SHA-256 digest:` and what
  `openssl x509 -outform DER | sha256sum` gives for the cert file.
- `preferredSigner` (optional) pins the expected app signer for updates.
- `metadata.added` and `lastUpdated` are required longs (unix ms).
- `manifest.versionName` and `versionCode` are required; `usesSdk` optional.
- Icons: `repo.icon` and `metadata.icon` are locale maps to
  `{"name", "sha256", "size"}` (file entries); `metadata.icon` optional.

## index-v1 (legacy fallback)

`index-v1.jar` is a signed JAR containing `index-v1.json`. Client verification
is the same JAR signature check, but the only allowed manifest digest
attributes are `SHA1-Digest` and `SHA-256-Digest` (so sign with SHA-256 or
SHA-1; `apksigner --min-sdk-version 23` picks SHA-256).

```json
{
  "repo": {
    "timestamp": 1700000000000,
    "version": 30000,
    "name": "Example",
    "icon": "pkg.png",
    "address": "https://host/project/fdroid/repo",
    "description": "…"
  },
  "requests": {"install": [], "uninstall": []},
  "apps": [{
    "packageName": "pkg",
    "name": "Example",
    "summary": "…",
    "description": "…",
    "license": "MIT",
    "sourceCode": "https://…",
    "categories": ["Internet"],
    "added": 1700000000000,
    "lastUpdated": 1700000000000,
    "icon": "pkg.png",
    "suggestedVersionCode": "102039",
    "suggestedVersionName": "1.2.3"
  }],
  "packages": {
    "pkg": [{
      "added": 1700000000000,
      "apkName": "app-v1.2.3.apk",
      "hash": "<apk sha256 hex>",
      "hashType": "sha256",
      "size": 43807386,
      "packageName": "pkg",
      "versionCode": 102039,
      "versionName": "1.2.3",
      "minSdkVersion": 21,
      "targetSdkVersion": 36,
      "nativecode": ["arm64-v8a"],
      "signer": "<apk signer cert sha256 hex>",
      "uses-permission": [["android.permission.INTERNET", null]],
      "uses-permission-sdk-23": [["…", 28]]
    }]
  }
}
```

Notes:

- `repo.icon` and `app.icon` are file **names** inside `icons/`.
- `suggestedVersionCode` is a **string** in v1; `versionCode` is a number.
- `uses-permission` entries are `[name, maxSdkVersion]` arrays (max may be
  `null`). `uses-permission-sdk-23` is the API-23-specific list.
- `packages.<id>` is a list, newest (highest versionCode) first.
- `repo.version` / `entry.version` = 30000 (`fdroidserver`'s
  `METADATA_VERSION`).

## Signing the index JARs

`fdroidserver`'s `signindex.sign_jar` signs the JSON JAR with:

```
apksigner sign --min-sdk-version 23 --max-sdk-version 24 \
  --v1-signing-enabled true --v2-signing-enabled false \
  --v3-signing-enabled false --v4-signing-enabled false \
  --ks <keystore> --ks-pass env:… --ks-key-alias <alias> <jar>
```

or, with raw key material, `--key <PKCS#8 DER> --cert <PEM/DER>`. The JAR is
a zip containing the JSON file at its root (no directory); after signing it has
`META-INF/MANIFEST.MF`, `META-INF/<name>.SF`, `META-INF/<name>.RSA` (or `.EC`)
and per-entry `SHA-256-Digest` attributes.

`apksigner verify` cannot verify plain JARs (it wants an AndroidManifest.xml);
use `jarsigner -verify` locally to sanity-check the signature.

## Key sizes / fingerprint

- The client requires the repo signing certificate DER encoding to be at least
  256 bytes (512 hex chars). RSA 2048+ (4096 is fine) satisfies this.
- The fingerprint shown to users is the SHA-256 of the DER certificate
  (`sha256(cert.encoded)` in hex), the same value `setup-key.sh` prints.
- The repository signer can be a different key from the app signing key.

## GitHub Pages via Actions

- One-time: repo Settings → Pages → Build and deployment → Source: **GitHub
  Actions**.
- Deploy job permissions: `pages: write`, `id-token: write`, `contents: read`;
  environment `github-pages`; `concurrency: group: pages`; steps
  `actions/configure-pages` → `actions/upload-pages-artifact` (path = site dir,
  e.g. `fdroid-site` containing `fdroid/repo/…`) → `actions/deploy-pages`.
- Site URL: `https://<owner>.github.io/<project>/` (for project sites);
  repo URL: `https://<owner>.github.io/<project>/fdroid/repo`.
- Pages serves static files as-is for Actions deployments (no Jekyll). For
  Pages from a branch, add `.nojekyll` at the site root.

## Other things worth knowing

- The F-Droid client only allows repositories over HTTPS (or localhost) for
  remote hosts; `http://` is offered for local/onion addresses.
- A repository can list multiple packages; `fdroidrepo` intentionally handles
  one package per repository directory.
- `fdroidserver`-generated repos also contain `diff/`, `archive/`, website
  files and v0 `index.jar`/`index.xml`; none of these are needed by current
  clients. index-v1 is only a fallback for old clients.
