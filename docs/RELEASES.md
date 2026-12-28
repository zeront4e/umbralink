# Releasing

Releases are driven by a **version tag** that matches the version in
[`internal/version/version.go`](../internal/version/version.go). Two GitHub Actions
workflows in [`.github/workflows/`](../.github/workflows/) do the work:

1. **`Create release tag`** (manual) - on *Actions → Create release tag → Run
   workflow* it reads the version from `internal/version/version.go` (or an
   explicit version you type in), then creates and pushes a tag of exactly that
   name (e.g. version `1.0.0` → tag `1.0.0`). It refuses to overwrite a tag
   that already exists, so bump the version and commit first if you've already
   released it.
2. **`Release`** (automatic) - triggered by any `N.N.N` / `vN.N.N` tag. It
   builds **all** artifacts for that version and opens a GitHub release listing
   every commit since the previous release:
   * **Linux amd64** - unified binary with the Fyne GUI + a portable
     **AppImage** (`umbralink-<version>-x86_64.AppImage`);
   * **Linux arm64** - pure‑Go headless binary;
   * **Android** - version‑suffixed **APK**
     (`umbralink-android-arm64-v<version>.apk`);
   * **Docker** - the one‑image server/client build, pushed to
     **`ghcr.io/zeront4e/umbralink:<version>`** and
     **`:latest`** (public, plus a `:<sha>` tag);
   * **F-Droid repository** - stable releases are added to the project's custom
     F-Droid repository on GitHub Pages (`https://zeront4e.github.io/umbralink`,
     files under `/fdroid/repo/`), built and signed by the vendored
     [`easy-fdroid-repo`](https://github.com/zeront4e/easy-fdroid-repo) binary
     in `tools/easy-fdroid-repo/` in the Android job
     and deployed by the `publish-fdroid` job;
   * a **`CHECKSUMS.txt`** of every uploaded artifact.

So to ship a release you only change the version in
`internal/version/version.go`, commit it, and run the *Create release tag*
workflow. To pull the published image:

```sh
docker pull ghcr.io/zeront4e/umbralink:<version>
```

All the **repository-level settings** the workflows depend on (workflow
permissions, secrets, Pages source, the `github-pages` environment's tag rule)
are documented in
[`.github/workflows/README.md`](../.github/workflows/README.md).

## Android signing key (one-time setup)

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

## F-Droid repository (one-time setup)

The `publish-fdroid` job deploys the generated repository directory to GitHub
Pages. Before the first stable release that should publish it:

1. **Create the repository signing key** - the index JARs (`entry.jar`,
   `index-v1.jar`) are signed with a dedicated key, its certificate fingerprint
   is what F-Droid shows when a user adds the repository. Generate the key
   once (output stays in the gitignored `fdroid-repo-signing/`):

   ```sh
   scripts/setup-key.sh --out ./fdroid-repo-signing  # from a clone of https://github.com/zeront4e/easy-fdroid-repo
   ```

   Add the two printed base64 values as GitHub Actions secrets
   `FDROID_REPO_KEY` and `FDROID_REPO_CERT` (the script prints the
   `gh secret set` commands). The fingerprint it prints must match the one in
   [Install via F-Droid](../README.md#f-droid-custom-repository), if you
   generate a new key, update that value.
2. **Enable GitHub Pages**: repo *Settings → Pages → Build and deployment →
   Source: **GitHub Actions***. (The `Configure Pages` step now also creates
   the site itself on first use, this is only needed if you want it ready
   ahead of the first run.)
3. **Allow tag deployments** on the `github-pages` environment
   (*Settings → Environments → `github-pages` → "Deployment branches and tags"*:
   **All branches and tags**, or a `*` tag rule) - otherwise the
   tag-triggered release is rejected by the environment protection rule.
   See [.github/workflows/README.md](../.github/workflows/README.md).
4. The app metadata shown in F-Droid lives in
   [`build/fdroid/app.json`](../build/fdroid/app.json), the icon is
   `build/assets/umbralink-icon.png`.

The F-Droid tool is the standalone `easy-fdroid-repo` project
(`github.com/zeront4e/easy-fdroid-repo`), vendored here as a committed
linux/amd64 binary in `tools/easy-fdroid-repo/` (see its `VERSION` file) so
release CI never builds or downloads it. See
[its README](https://github.com/zeront4e/easy-fdroid-repo) and the agent
skill under `skill/` there. To update the vendored binary, follow the
skill's update procedure (checksum-verified download, then commit).
