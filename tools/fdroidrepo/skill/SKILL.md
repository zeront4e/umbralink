---
name: fdroid-repo
description: "Publish an Android APK to a self-hosted, custom F-Droid repository (F-Droid, Droid-ify, Neo Store): generate and sign the F-Droid index (index-v2 + index-v1), set up the repository signing key and CI secrets, deploy the repo via GitHub Pages, and write the README install instructions. Use when the user wants an app installable via F-Droid, asks how F-Droid repositories work, wants a custom F-Droid repo for their releases, or needs an APK release pipeline for F-Droid."
---

# Custom F-Droid repository

Use the tool `github.com/zeront4e/fdroidrepo` (source: `tools/fdroidrepo/` in
the umbralink repo, or next to this skill's parent directory when this skill
is used from inside that repo). Everything in this skill is project-agnostic —
substitute the target project's package name, URLs and paths.

## 1. Get the tool

Check, in order:

```sh
command -v fdroidrepo                      # already installed?
ls tools/fdroidrepo/go.mod                 # project already vendors it?
```

If neither: copy the self-contained module from a checkout of
`https://github.com/zeront4e/umbralink` (`tools/fdroidrepo/`, no third-party
dependencies) into the target project's `tools/fdroidrepo/` (the tool then also
lives in the target repo and can be updated independently), or build it
outside the project and pass the binary path to the commands below:

```sh
(cd tools/fdroidrepo && go build -o ../../fdroidrepo-bin .)
```

The tool needs the Android SDK build-tools (`aapt2` + `apksigner`, or
`apksigner` on PATH plus a `java` on PATH / `$JAVA_HOME`) when it runs.

## 2. Decide the repository URL and hosting

- **Hosting (recommended): GitHub Pages via Actions.** The release workflow
  generates the repo directory as an artifact and deploys it with
  `actions/upload-pages-artifact` + `actions/deploy-pages`. One-time setting:
  repo **Settings → Pages → Build and deployment → Source: GitHub Actions**.
- **The `/fdroid/repo` gotcha**: the F-Droid client appends `/fdroid/repo` to
  any repo URL that does not already end in `repo`, `archive` or `fdroid`. So
  host the files under `<site-root>/fdroid/repo/` and set the index address to
  `https://<owner>.github.io/<project>/fdroid/repo`. Users then enter the short
  `https://<owner>.github.io/<project>` URL.
- **APKs cannot be linked from GitHub release assets**: the client resolves
  every index file name (`/<apk>`, `/index-v2.json`, `/icons/…`) by appending
  it as a path segment to the repo URL. The APK (a byte-identical copy of the
  release artifact is fine) must be deployed under the repo URL.
- Alternative hosting: any HTTPS static host, or a GitHub Pages branch
  (`--repo-dir fdroid/repo` in the branch, empty `.nojekyll` at the branch
  root). With a persistent repo directory, `fdroidrepo add` merges the
  existing `index-v2.json` and keeps old versions (`--keep N` prunes).

## 3. Repository signing key (once)

The index JARs (`entry.jar`, `index-v1.jar`) must be signed by a dedicated
repository key; the F-Droid client shows its certificate SHA-256 fingerprint
when a user adds the repo and pins it afterwards. Never commit the private key.

```sh
tools/fdroidrepo/scripts/setup-key.sh --out ./fdroid-repo-signing
```

It creates `repo-key.pk8`, `repo-cert.pem`, their base64 forms, prints the
**fingerprint** and the commands to add the CI secrets:

```sh
gh secret set FDROID_REPO_KEY  < ./fdroid-repo-signing/repo-key.b64
gh secret set FDROID_REPO_CERT < ./fdroid-repo-signing/repo-cert.b64
```

Add `fdroid-repo-signing/` to the project's `.gitignore`. In CI, decode the
secrets with `base64 -d` into `$RUNNER_TEMP` (chmod 700, umask 077) and pass
`--key` / `--cert` to the tool. If the secrets are missing, fail the job with
a message pointing to `setup-key.sh`.

## 4. App metadata and icon

```sh
tools/fdroidrepo/init-metadata --apk app.apk --out app.json   # skeleton from the APK
```

Edit `app.json` (fields: required `name`, `summary`, `description`, `license`;
optional `packageName`, `sourceCode`, `issueTracker`, `webSite`, `categories`,
`authorName`, `authorEmail`, `authorWebSite`, `donate`, `repoName`,
`repoDescription`). Unknown fields are rejected. Provide a PNG icon.
See `assets/metadata.example.json` in this skill or
`tools/fdroidrepo/examples/metadata.example.json`.

## 5. CI: generate the repo and deploy it

In the job that already builds the APK (it has the Android build-tools and the
`apksigner`/`aapt2` paths):

1. Build the tool if it is vendored (it is its own Go module, so build from
   inside it): `go -C tools/fdroidrepo build -o "$RUNNER_TEMP/fdroidrepo" .`.
2. Decode the secrets, set `JAVA_HOME`/PATH to a JDK, and run:

   ```sh
   "$RUNNER_TEMP/fdroidrepo" add \
     --repo-dir fdroid-site/fdroid/repo \
     --address "https://${OWNER}.github.io/${PROJECT}/fdroid/repo" \
     --apk "dist/<release-apk-name>.apk" \
     --metadata app.json \
     --icon icon.png \
     --key "$RUNNER_TEMP/fdroid-signing/repo-key.pk8" \
     --cert "$RUNNER_TEMP/fdroid-signing/repo-cert.pem" \
     --apksigner "$ANDROID_BUILD_TOOLS/apksigner" \
     --keep 1
   ```

   `--keep 1` keeps only the latest version (good for fresh-deploy hosting like
   the Actions Pages artifact, where each run starts from an empty dir). The
   tool derives package, versionCode/versionName, SDK versions, permissions,
   native code and the APK signer SHA-256 from the APK itself, writes
   `index-v2.json`, `entry.json`, `index-v1.json`, `entry.jar`, `index-v1.jar`,
   the copied APK and `icons/<package>.png`, and self-checks the signed JARs.
3. Upload `fdroid-site` (artifact `fdroid-repo`). Skip this for prereleases.
4. In a `publish-fdroid` job (`needs: [build-android-job, release]`, only for
   stable releases; `permissions: pages: write` + `id-token: write`;
   `environment: github-pages`; `concurrency: group: pages`): download the
   artifact to `fdroid-site`, then `actions/configure-pages`,
   `actions/upload-pages-artifact` (path `fdroid-site`), `actions/deploy-pages`.
   Pin the actions to full commit SHAs like the rest of the workflow.

A ready-to-adapt snippet is in `assets/release-workflow.yml`.

## 6. README: install instructions

Add a short section under the Android/install area (template:
`assets/install-readme-snippet.md`):

1. Install F-Droid (<https://f-droid.org>) — Droid-ify and Neo Store accept
   the same repository URL.
2. Settings → Repositories → `+` → add the short URL
   `https://<owner>.github.io/<project>`.
3. Compare the fingerprint shown with the repository certificate's SHA-256
   fingerprint (from `setup-key.sh`; put the value in the README) and confirm.
4. Refresh, search for the app and install. Updates arrive through F-Droid on
   every stable release (prereleases are not published).

Also document the maintainer setup (secrets, Pages source = GitHub Actions,
where the fingerprint comes from) in the project's releasing/maintainer docs.

## 7. Verify

- Run the tool locally once against a real APK with a scratch key and inspect
  the output: `jq . fdroid-site/fdroid/repo/entry.json fdroid-site/fdroid/repo/index-v2.json`,
  `jarsigner -verify fdroid-site/fdroid/repo/entry.jar fdroid-site/fdroid/repo/index-v1.jar`.
- Check `entry.json.index.sha256`/`size` match `index-v2.json`, that each
  version's `file.sha256`/`size` match the APK, and that
  `manifest.signer.sha256[0]` equals `apksigner verify --print-certs <apk>`.
- Check `repo.address` equals the URL the client fetches (short URL +
  `/fdroid/repo`), and that `entry.timestamp` increases on every publish.
- After the first release, fetch
  `https://<owner>.github.io/<project>/fdroid/repo/entry.jar` (200) and add the
  short URL in the F-Droid client; the fingerprint must match the README.

## Pitfalls

- Index JARs must be signed by a **single** signer with a single-certificate
  chain and SHA-256 digests (the tool handles this via `apksigner` v1-only
  signing; do not replace it with a stock `jar cf` + arbitrary signing setup).
- The APK signer must stay the same across updates (Android and the client
  enforce it). A debug-signed APK is accepted by the client; the index records
  the actual signer.
- `versionCode` must increase per release; the index timestamp must increase
  (the tool bumps it automatically when it sees the previous index).
- The F-Droid client needs HTTPS (or localhost) for repositories.
- More background on the formats and client verification rules:
  `references/fdroid-format.md`. Full tool manual: `../README.md`.
