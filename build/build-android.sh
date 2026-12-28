#!/usr/bin/env bash
#
# build-android.sh - build the sideloadable Android APK (arm64-v8a) of the
# umbralink Fyne GUI client using the toolchains under ./third_party (created
# by ./build/setup-android.sh). The result lands in dist/umbralink.apk.
#
# The APK is packaged by the fyne CLI (non-release mode). After packaging it
# is post-processed for current Android: targetSdkVersion is raised 29 -> 36
# (so newer devices do not warn "built for an old Android version"); the
# custom Java (the foreground service plus the camera and
# notification-permission trampolines, cmd/umbralink/android/*.java) is
# compiled and injected as classes2.dex (the Fyne packager does not compile
# custom Java); the android:foregroundServiceType and
# android:usesCleartextTraffic attributes are injected into the compiled
# binary manifest via tools/manifestpatch (the Fyne manifest encoder
# predates both attributes); and it is re-signed with the release
# signing key.
#
# Signing: by default the key + certificate are read from
# ./android-signing/release-key.pk8 and release-cert.pem (generated once by
# ./build/setup-signing-key.sh; the directory is gitignored), or pass
# --key/--cert. The release workflow decodes them from the
# ANDROID_SIGNING_KEY / ANDROID_SIGNING_CERT secrets. For a throwaway local
# build without a release key, --debug signs with the public Fyne debug key
# committed in build/android/signing (never use that for a release).
#
# Usage:
#   ./build/build-android.sh                  build with the version from internal/version
#   ./build/build-android.sh --version 1.2.3  pin a specific version
#   ./build/build-android.sh --build 42       set android:versionCode
#   ./build/build-android.sh --key FILE --cert FILE  sign with this key/cert
#   ./build/build-android.sh --debug          sign with the public Fyne debug key
#
set -euo pipefail

VERSION=""
BUILD_NUMBER=""
KEY_PATH=""
CERT_PATH=""
DEBUG_SIGN=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) VERSION="$2"; shift 2 ;;
    --build)   BUILD_NUMBER="$2"; shift 2 ;;
    --key)     KEY_PATH="$2"; shift 2 ;;
    --cert)    CERT_PATH="$2"; shift 2 ;;
    --debug)   DEBUG_SIGN=1; shift ;;
    -h|--help) grep '^# ' "$0" | sed 's/^# //'; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TP="$ROOT/third_party"

if [ ! -x "$TP/jdk/bin/javac" ] || [ ! -x "$TP/bin/fyne" ]; then
  echo "error: toolchain missing under ./third_party - run ./build/setup-android.sh first" >&2
  exit 1
fi

VERSION="${VERSION:-$(sed -n 's/.*Version = "\([^"]*\)".*/\1/p' "$ROOT/internal/version/version.go" | head -1)}"
VERSION="${VERSION:-0.1.0}"
BUILD_NUMBER="${BUILD_NUMBER:-1}"

case "$VERSION" in
  *[!A-Za-z0-9._+-]*|'') echo "error: invalid --version '$VERSION'" >&2; exit 2 ;;
esac
case "$BUILD_NUMBER" in
  *[!0-9]*|'') echo "error: --build must be a positive integer (got '$BUILD_NUMBER')" >&2; exit 2 ;;
esac

# Resolve the APK signing key/certificate. A release key is the default; the
# public Fyne debug key is only used when explicitly requested with --debug.
if [[ "$DEBUG_SIGN" == "1" ]]; then
  if [[ -n "$KEY_PATH" || -n "$CERT_PATH" ]]; then
    echo "error: --debug cannot be combined with --key/--cert" >&2
    exit 2
  fi
  KEY_PATH="$ROOT/build/android/signing/debug_key.der"
  CERT_PATH="$ROOT/build/android/signing/debug_cert.pem"
elif [[ -z "$KEY_PATH" && -z "$CERT_PATH" ]]; then
  if [[ -f "$ROOT/android-signing/release-key.pk8" && -f "$ROOT/android-signing/release-cert.pem" ]]; then
    KEY_PATH="$ROOT/android-signing/release-key.pk8"
    CERT_PATH="$ROOT/android-signing/release-cert.pem"
  fi
fi

if [[ -z "$KEY_PATH" || -z "$CERT_PATH" ]]; then
  echo "error: no Android signing key/certificate found" >&2
  echo "       run ./build/setup-signing-key.sh once (creates the gitignored ./android-signing/)," >&2
  echo "       pass --key FILE --cert FILE, or pass --debug for a local debug-signed APK" >&2
  exit 1
fi

if [[ ! -f "$KEY_PATH" ]]; then
  echo "error: signing key not found: $KEY_PATH" >&2
  exit 1
fi
if [[ ! -f "$CERT_PATH" ]]; then
  echo "error: signing certificate not found: $CERT_PATH" >&2
  exit 1
fi

# Make relative --key/--cert paths absolute before the script changes directory.
KEY_PATH="$(cd "$(dirname "$KEY_PATH")" && pwd)/$(basename "$KEY_PATH")"
CERT_PATH="$(cd "$(dirname "$CERT_PATH")" && pwd)/$(basename "$CERT_PATH")"

if [[ "$DEBUG_SIGN" == "1" ]]; then
  echo "warning: signing with the public Fyne debug key (local development only; not a release signature)" >&2
fi

# The custom AndroidManifest.xml is used verbatim by the packager (it ignores
# -app-version / -app-build for a custom manifest), but the committed copy
# carries no version: android:versionCode / android:versionName are injected
# here from internal/version/version.go (or --version) and the file is
# restored after the build, so the working tree stays clean and
# internal/version/version.go remains the single source of truth.

MANIFEST="$ROOT/cmd/umbralink/AndroidManifest.xml"

# Serialize concurrent builds that would otherwise edit the tracked manifest
# in place at the same time (and restore each other's copy).
LOCK_FILE="${TMPDIR:-/tmp}/umbralink-android-manifest-$(id -u).lock"
if command -v flock >/dev/null 2>&1; then
  exec 9>"$LOCK_FILE"
  flock 9
fi

MANIFEST_BAK="$(mktemp "${TMPDIR:-/tmp}/umbralink-manifest.XXXXXX")"

cp -f "$MANIFEST" "$MANIFEST_BAK"

trap 'cp -f "$MANIFEST_BAK" "$MANIFEST"; rm -f "$MANIFEST_BAK"' EXIT

sed -i \
  -e '/android:versionCode/d' \
  -e '/android:versionName/d' \
  -e "s/^\([[:space:]]*\)package=\"io.umbralink\">$/\1package=\"io.umbralink\"\n\tandroid:versionCode=\"${BUILD_NUMBER}\"\n\tandroid:versionName=\"${VERSION}\">/" \
  "$MANIFEST"

grep -q "android:versionName=\"${VERSION}\"" "$MANIFEST" || {
  echo "error: failed to inject the version into $MANIFEST (did its format change?)" >&2
  exit 1
}

export JAVA_HOME="$TP/jdk"
export ANDROID_HOME="$TP/android"
export ANDROID_NDK_HOME="$TP/android/ndk"
export PATH="$JAVA_HOME/bin:$TP/bin:$PATH"
# 16 KB page-size devices (Android 15/16): link the native library with
# 16 KB-aligned LOAD segments, otherwise dlopen fails and the app closes
# instantly on launch.
export CGO_LDFLAGS="-Wl,-z,max-page-size=16384 -Wl,-z,common-page-size=16384"

# The mobile packager resolves the app's main package from the current
# working directory (no package path or --src is accepted for mobile), so
# build from cmd/umbralink. The APK is written to the same directory.
cd "$ROOT/cmd/umbralink"
mkdir -p "$ROOT/dist"

fyne package \
  -os android/arm64 \
  -app-id io.umbralink \
  -name umbralink \
  -app-version "$VERSION" \
  -app-build "$BUILD_NUMBER" \
  -icon "$ROOT/build/assets/umbralink-icon.png"

mv -f umbralink.apk "$ROOT/dist/umbralink.apk"

# The Fyne CLI hardcodes targetSdkVersion=29 for non-release builds, which
# makes newer devices warn that the app was built for an old Android version.
# Post-process the APK: raise targetSdkVersion to 36 (go run ./tools/apkpatch
# also drops the stale v1 JAR signature), then re-align and re-sign with the
# resolved key + cert.
BT="$TP/android/build-tools/34.0.0"
cd "$ROOT"
go run ./tools/apkpatch -target 36 dist/umbralink.apk

# Compile the custom Java in cmd/umbralink/android (the camera trampoline, the
# foreground service, and the notification-permission trampoline) and inject it
# as classes2.dex. The Fyne mobile packager does not compile custom Java (it
# embeds a fixed pre-built classes.dex), so the classes are dexed here and
# added as a second DEX. It is injected after apkpatch (which drops the stale
# v1 signature) and before zipalign/sign, so the v2 signature covers the new
# entry.
command -v python3 >/dev/null 2>&1 || {
  echo "error: python3 is required to inject classes2.dex but was not found on PATH" >&2
  exit 1
}
ANDROID_JAR="$TP/android/platforms/android-34/android.jar"
CAMWORK="$ROOT/dist/.cambuild"
rm -rf "$CAMWORK"
mkdir -p "$CAMWORK/obj"
"$TP/jdk/bin/javac" \
  -encoding UTF-8 \
  -source 8 -target 8 \
  -bootclasspath "$ANDROID_JAR" \
  -classpath "$ANDROID_JAR" \
  -d "$CAMWORK/obj" \
  "$ROOT/cmd/umbralink/android/"*.java
"$BT/d8" \
  --lib "$ANDROID_JAR" \
  --min-api 21 \
  --output "$CAMWORK" \
  "$CAMWORK"/obj/io/umbralink/*.class
python3 - dist/umbralink.apk "$CAMWORK/classes.dex" <<'PY'
# Rewrite the APK with the new DEX entry. The rewrite target is an
# unpredictable mkstemp name in the APK's own directory (never a fixed
# "<apk>.tmp" name: a pre-planted symlink at a predictable path would let
# the atomic rename replace an arbitrary file the build user owns); the
# move itself is os.replace, which is atomic on the same filesystem.
import os, sys, tempfile, zipfile
apk, dex = sys.argv[1], sys.argv[2]
with open(dex, "rb") as f:
    dexdata = f.read()
fd, tmp = tempfile.mkstemp(prefix=".umbralink-apk-", suffix=".tmp", dir=os.path.dirname(apk) or ".")
os.close(fd)
try:
    with zipfile.ZipFile(apk, "r") as zin, zipfile.ZipFile(tmp, "w") as zout:
        for item in zin.infolist():
            zout.writestr(item, zin.read(item.filename))
        info = zipfile.ZipInfo("classes2.dex", date_time=(1980, 1, 1, 0, 0, 0))
        info.compress_type = zipfile.ZIP_STORED
        info.external_attr = 0o644 << 16
        zout.writestr(info, dexdata)
    os.chmod(tmp, 0o644)
    os.replace(tmp, apk)
except BaseException:
    os.unlink(tmp)
    raise
print("injected classes2.dex (%d bytes)" % len(dexdata))
PY
rm -rf "$CAMWORK"

# Inject the android:foregroundServiceType="specialUse" attribute into the
# <service> element and android:usesCleartextTraffic="false" into the
# <application> element of the compiled binary manifest. The Fyne manifest
# encoder predates both attributes (its resource table cannot reference
# them), so they are added after the fact. It runs after apkpatch (which
# drops the stale v1 signature) and before zipalign, so the re-aligned,
# re-signed APK carries the patched manifest.
go run ./tools/manifestpatch dist/umbralink.apk

"$BT/zipalign" -f 4 dist/umbralink.apk dist/umbralink-aligned.apk
"$BT/apksigner" sign \
  --key "$KEY_PATH" \
  --cert "$CERT_PATH" \
  --out dist/umbralink.apk dist/umbralink-aligned.apk
rm -f dist/umbralink-aligned.apk
"$BT/zipalign" -c 4 dist/umbralink.apk
"$BT/apksigner" verify dist/umbralink.apk
"$BT/apksigner" verify --print-certs dist/umbralink.apk | grep -E '^Signer #1 certificate (DN|SHA-256 digest):'
"$BT/aapt2" dump badging dist/umbralink.apk | grep -E "sdkVersion|targetSdkVersion"

echo "built: $ROOT/dist/umbralink.apk (v${VERSION}, code ${BUILD_NUMBER})"
