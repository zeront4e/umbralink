### Install via F-Droid (custom repository)

The app is not in the official F-Droid repository; install it from the
project's own F-Droid repository:

1. Install [F-Droid](https://f-droid.org) (Droid-ify and Neo Store accept the
   same repository URL).
2. In F-Droid open **Settings → Repositories → Add repository (+)** and enter
   `https://<owner>.github.io/<project>` (the client appends `/fdroid/repo`
   automatically).
3. Confirm that the repository signing certificate fingerprint matches:

   ```
   SHA-256: <certificate-fingerprint-from-setup-key.sh>
   ```

4. Go back, refresh the repository (pull down on the app list), search for
   **<app name>** and install. New stable releases appear as F-Droid updates.

Replace `<owner>`, `<project>`, `<app name>` and the fingerprint. If the
repository is hosted elsewhere, use that HTTPS base URL instead (the files
must live under `/fdroid/repo` relative to the URL users enter, unless the URL
itself ends in `/repo`).
