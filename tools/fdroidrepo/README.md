# fdroidrepo

`github.com/zeront4e/fdroidrepo` — build and sign a self-hosted,
F-Droid-compatible repository for a prebuilt Android APK.

Point the F-Droid client (or Droid-ify / Neo Store) at the repository URL and
your app installs and updates through F-Droid. The tool works for any Android
app: it reads everything about an APK from the APK itself and writes both index
formats the F-Droid client understands:

* **index-v2** (primary): `entry.jar` (signed JAR with `entry.json`) →
  `index-v2.json`
* **index-v1** (fallback for older clients): `index-v1.jar` (signed JAR with
  `index-v1.json`)

The tool is a standalone Go module with **no dependencies outside the standard
library**. It only needs the Android SDK build-tools (`aapt2` and `apksigner`,
or a JDK on PATH for the `apksigner` launcher script).

## What's in this directory

| Path | What |
|---|---|
| `*.go` | the tool (CLI: `add`, `init-metadata`) |
| `scripts/setup-key.sh` | one-time generator for the repository signing key + certificate |
| `examples/metadata.example.json` | metadata file template |
| `skill/` | an agent skill ([SKILL.md](skill/SKILL.md)) describing the full workflow for any project |
| `../umbralink` usage | this repository's own release workflow and `build/fdroid/app.json` |

## Build / install

```sh
# from this directory
go build -o fdroidrepo .

# or install into $GOBIN
go install .

# or copy this whole directory into another project (any path works; it is
# a self-contained module) and build it there
```

The `apksigner` launcher needs `java` on PATH. If only `JAVA_HOME` is set, the
tool adds `$JAVA_HOME/bin` to the subprocess PATH for you. If you pass
`--apksigner /path/to/build-tools/<v>/apksigner`, `aapt2` is taken from the same
directory automatically.

## Quick start (any app)

1. **Create a repository signing key** (once; the key signs the index, not the
   APK; keep it secret, e.g. in CI secrets):

   ```sh
   scripts/setup-key.sh --out ./fdroid-repo-signing
   ```

   It prints the certificate **SHA-256 fingerprint** (users compare this when
   adding the repo) and the base64 values for the `FDROID_REPO_KEY` /
   `FDROID_REPO_CERT` secrets.

2. **Write a metadata file** (`app.json`) — start from the skeleton:

   ```sh
   fdroidrepo init-metadata --apk app.apk > app.json
   # edit: summary, description, license, sourceCode, ...
   ```

   See [`examples/metadata.example.json`](examples/metadata.example.json) and
   the field table below.

3. **Generate the repository directory** for a release APK:

   ```sh
   fdroidrepo add \
     --repo-dir site/fdroid/repo \
     --address https://<owner>.github.io/<project>/fdroid/repo \
     --apk dist/app-android-arm64-v1.2.3.apk \
     --metadata app.json \
     --icon icon.png \
     --key fdroid-repo-signing/repo-key.pk8 \
     --cert fdroid-repo-signing/repo-cert.pem
   ```

   `--address` is the URL the index records and the F-Droid client fetches
   from. It must be the URL the client normalizes to when the user adds the
   repository — see [Repository URL](#repository-url-the-fdroid-repo-gotcha).

4. **Host the directory** at that URL over HTTPS (GitHub Pages via Actions is
   the recommended way — see [Hosting](#hosting)). With GitHub Pages and
   `--repo-dir site/fdroid/repo` deployed at the site root, users enter
   `https://<owner>.github.io/<project>` and the client appends `/fdroid/repo`
   itself.

5. **Add the repo in F-Droid**: Settings → Repositories → `+` → enter
   `https://<owner>.github.io/<project>` → confirm the fingerprint shown matches
   the one from `setup-key.sh` → refresh → search for the app → install.

## Repository URL (the `/fdroid/repo` gotcha)

The F-Droid client normalizes the URL a user types
(`RepoUriGetter.getUri` in fdroidclient): if the path does **not** end in
`repo`, `archive` or `fdroid`, it appends `/fdroid/repo` (a URL ending in
`fdroid` gets `/repo` appended). So:

| User types | Client fetches from |
|---|---|
| `https://example.github.io/app` | `https://example.github.io/app/fdroid/repo/entry.jar` … |
| `https://example.github.io/app/fdroid/repo` | same (used as is) |
| `https://host/repo` | `https://host/repo/entry.jar` … (used as is) |

Therefore:

* Host the files under `<site-root>/fdroid/repo/` and set
  `--address https://<site-root>/fdroid/repo`; tell users to enter the short
  `<site-root>` URL. This is the default layout the tool expects
  (`--repo-dir site/fdroid/repo`).
* The index's `repo.address` should equal the normalized URL (the client
  compares them; a mismatch makes it treat the entered URL as a mirror).
* Every file referenced by the index (`/entry.jar` is not referenced, but
  `/index-v2.json`, `/icons/<name>.png`, `/<apk-name>`) is fetched by appending
  its path to the repo URL. **APK paths are relative path segments** — you
  cannot point the index at absolute URLs such as GitHub release assets. The
  APK has to live under the repository URL (a byte-identical copy of your
  release artifact is fine).

## CLI reference

### `fdroidrepo add`

```
fdroidrepo add --repo-dir DIR --address URL --apk FILE --metadata FILE \
               --icon PNG --key KEY --cert CERT \
               [--apksigner PATH] [--aapt2 PATH] [--keep N] [--timestamp MS]
```

| Flag | Meaning |
|---|---|
| `--repo-dir` | Directory the repository files are written to (created if missing). |
| `--address` | Repository URL stored in the index (`repo.address`), no trailing slash. |
| `--apk` | The APK to publish. It is copied into `--repo-dir` under its base name. |
| `--metadata` | Metadata JSON file (see below). |
| `--icon` | PNG app icon (also used as the repository icon). |
| `--key` | Repository signing private key, PKCS#8 DER (from `setup-key.sh`). |
| `--cert` | Repository signing certificate, PEM or DER. |
| `--apksigner` | `apksigner` binary. Default: `apksigner` from PATH (with `java` from PATH or `$JAVA_HOME/bin`). |
| `--aapt2` | `aapt2` binary. Default: next to `apksigner`, else from PATH. |
| `--keep N` | Keep only the N newest versions (by `versionCode`) in the index and delete the pruned APKs from disk. Default `0` = keep all. |
| `--timestamp` | Index timestamp in unix milliseconds. Default: now. The tool always bumps it above the previous timestamp. |

What it does:

1. Reads the APK: package name, `versionCode`, `versionName`, min/target SDK,
   permissions (incl. `uses-permission-sdk-23` and `maxSdkVersion`), native
   code, features, application label (`aapt2 dump badging`) and the APK
   signer certificate SHA-256 (`apksigner verify --print-certs`).
2. Validates the metadata file (`packageName` must match the APK if set).
3. Copies the APK to `--repo-dir/<apk-name>` and the icon to
   `--repo-dir/icons/<package>.png`, overwriting an existing file.
4. If `--repo-dir/index-v2.json` exists, keeps the older versions from it and
   updates the app metadata (the `added` date is carried over). The repo
   directory hosts a single app.
5. Writes `index-v2.json`, `index-v1.json` and `entry.json` (atomically, via
   temp file + rename), then creates and signs `entry.jar` and `index-v1.jar`
   with `apksigner` (JAR-only v1 signature, SHA-256 digests, algorithms chosen
   for min/max SDK 23/24 — the same way `fdroidserver` signs indexes).
6. Re-opens each signed JAR and verifies it contains the exact JSON file and a
   JAR signature (`META-INF/MANIFEST.MF`, `.SF`, `.RSA`/`.EC`), then removes
   the APK files of pruned versions.

Output files in `--repo-dir`:

```
entry.jar           signed JAR containing entry.json
entry.json          {timestamp, version, index: {name, sha256, size, numPackages}, diffs}
index-v2.json       repo + packages.<id>.metadata + versions.<apk-sha256>
index-v1.jar        signed JAR containing index-v1.json
index-v1.json       legacy index (apps + packages)
icons/<pkg>.png     app + repo icon
<apk-name>          the APK
```

### `fdroidrepo init-metadata`

```
fdroidrepo init-metadata --apk FILE [--out FILE] [--apksigner PATH] [--aapt2 PATH]
```

Prints a metadata JSON skeleton with `packageName`, `name` (the APK's
application label) and an example category pre-filled.

## Metadata file (`--metadata app.json`)

| Field | Required | Notes |
|---|---|---|
| `name` | yes | App name. |
| `summary` | yes | One-line summary. |
| `description` | yes | Longer description. |
| `license` | yes | SPDX identifier, e.g. `MIT`, `Apache-2.0`, `GPL-3.0-or-later`. |
| `packageName` | no | If set it must equal the APK's package name; otherwise the APK's package is used. |
| `sourceCode`, `issueTracker`, `webSite` | no | URLs shown on the app page. |
| `categories` | no | e.g. `["Internet"]`, `["Security"]`, `["Development"]`. |
| `authorName`, `authorEmail`, `authorWebSite` | no | Author information. |
| `donate` | no | Donation URL. |
| `repoName`, `repoDescription` | no | Name/description of the repository itself; default to `name` and `summary`. |

Unknown JSON fields are rejected (catches typos). See
[`examples/metadata.example.json`](examples/metadata.example.json).

## Hosting

### GitHub Pages via Actions (recommended)

The repository directory is just static files. A typical release workflow:

1. In the job that builds the APK, decode the two secrets to files and run
   `fdroidrepo add --repo-dir fdroid-site/fdroid/repo ...`, then upload
   `fdroid-site` with `actions/upload-artifact`.
2. In a deploy job (`permissions: pages: write`, `id-token: write`,
   `environment: github-pages`), download the artifact and use
   `actions/configure-pages`, `actions/upload-pages-artifact` (path
   `fdroid-site`) and `actions/deploy-pages`.

One-time repository settings: **Settings → Pages → Build and deployment →
Source: GitHub Actions**. The site URL is `https://<owner>.github.io/<project>`
and the repo files are at `/fdroid/repo/`, so `--address` is
`https://<owner>.github.io/<project>/fdroid/repo` and users add
`https://<owner>.github.io/<project>`.

A ready-to-adapt, action-SHA-pinned workflow snippet lives in
[`skill/assets/release-workflow.yml`](skill/assets/release-workflow.yml).

### Any other static host / branch

Any HTTPS static host works (GitHub Pages from a branch, Cloudflare Pages,
Netlify, S3+CDN, nginx, …) as long as `index-v2.json`, `entry.jar`,
`index-v1.json`, `index-v1.jar`, `icons/` and the APKs are served from the
`--address` path. For GitHub Pages from a branch, add an empty `.nojekyll` file
at the site root so Jekyll does not touch the files, keep the repository files
in a directory (e.g. `fdroid/repo`) and point Pages at the branch — running
`fdroidrepo add --repo-dir fdroid/repo ...` without `--keep` keeps old versions
in place across releases.

## Signing keys and trust

* **APK signing key**: your app's own signing key. The tool records the APK's
  signer certificate SHA-256 in the index (`manifest.signer.sha256`,
  `preferredSigner`, and the v1 `signer` field). Android and the F-Droid client
  require the signer to stay the same across updates. A debug-signed APK works
  in a self-hosted repository.
* **Repository signing key** (`setup-key.sh`): signs `entry.jar` and
  `index-v1.jar`. The F-Droid client requires a JAR signature with a single
  signer certificate and a single-certificate chain; on first add it shows the
  certificate's SHA-256 fingerprint (trust on first use) and pins it. Publish
  the fingerprint in your README so users can compare. The key does not have to
  be the same as the APK key, and it should never be committed — keep it in
  CI secrets. Rotating it changes the fingerprint, so users have to re-add the
  repository.
* The index JARs are zip archives with a single JSON entry, signed by
  `apksigner` with `--v1-signing-enabled true --v2-signing-enabled false
  --v3-signing-enabled false --v4-signing-enabled false --min-sdk-version 23
  --max-sdk-version 24` (SHA-256 digests; the client rejects MD5/SHA-1
  manifests in index-v2).

## Verifying a generated repository

```sh
jarsigner -verify site/fdroid/repo/entry.jar site/fdroid/repo/index-v1.jar
jq . site/fdroid/repo/entry.json site/fdroid/repo/index-v2.json
```

Checks that matter (all enforced by the F-Droid client):

* `entry.json` → `index.sha256` equals the SHA-256 of `index-v2.json`, and
  `index.size` its byte size.
* Every `versions.<sha256>.file.sha256` and `size` matches the APK file, and
  `manifest.signer.sha256[0]` matches `apksigner verify --print-certs <apk>`.
* `entry.timestamp` is newer than the previously pushed index (the tool
  guarantees this when it reads the previous `index-v2.json`/`entry.json`).
* `repo.address` equals the URL the client fetches from (see
  [Repository URL](#repository-url-the-fdroid-repo-gotcha)).
* The signed JAR contains the exact `entry.json` / `index-v1.json` on disk.

To test without a device, serve the site root locally over HTTPS (the client
requires HTTPS or localhost) and add `https://…/fdroid/repo` in the F-Droid
client.

## Limitations

* One app (package) per repository directory.
* Only the JSON fields the tool knows are preserved from an existing
  `index-v2.json`; the directory should be managed by `fdroidrepo` (not mixed
  with an `fdroidserver`-generated repo in the same directory).
* No incremental `diff/` files in index-v2 (the full index is small and is
  downloaded each update); no `archive` repository; no screenshots/feature
  graphics; one locale (`en-US`).
* ABI is not restricted by the tool — it indexes whatever APK you give it
  (the `nativecode` field reflects the APK). An APK that only contains
  `arm64-v8a` native libraries is shown as such by the client.
* Version codes must increase across releases for clients to offer updates
  (that is up to your build).

## Agent skill

[`skill/`](skill/) contains an OpenCode/agent skill (`fdroid-repo`) that walks
another project through the whole setup: obtaining/building this tool, key
generation and CI secrets, the metadata file, the release workflow with GitHub
Pages, and the README install instructions. A deep dive on the index format and
client verification rules is in [`skill/references/fdroid-format.md`](skill/references/fdroid-format.md).

Install the skill for all projects (OpenCode global skills directory):

```sh
ln -s "$(pwd)/tools/fdroidrepo/skill" ~/.config/opencode/skills/fdroid-repo
# or copy it into a single project: cp -r tools/fdroidrepo/skill <project>/.opencode/skills/fdroid-repo
```
