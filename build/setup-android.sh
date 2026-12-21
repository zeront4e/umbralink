#!/usr/bin/env bash
#
# setup-android.sh - download the toolchains needed to build the Android APK
# (JDK, Android NDK, SDK platform + build-tools, fyne CLI) into the project's
# ./third_party directory. Nothing is installed on the host system.
#
# Idempotent: each artifact is skipped if already present.
#
# Layout:
#   third_party/jdk/                            Temurin JDK (pinned release,
#                                                SHA-256 verified on download)
#   third_party/android/ndk/                    Android NDK r26b
#   third_party/android/platforms/android-34/   SDK platform (android.jar)
#   third_party/android/build-tools/34.0.0/     aapt2, d8, ...
#   third_party/.gopath/                        GOPATH (module cache for the CLI)
#   third_party/.gocache/                       GOCACHE (build cache for the CLI)
#   third_party/bin/fyne                        fyne CLI (fyne.io/tools v1.7.2)
#
# Note: the Go caches live in dot-prefixed directories so that package
# patterns like `go build ./...` (which skip '.'/'_' directories) never
# descend into them.
#
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TP="$ROOT/third_party"
mkdir -p "$TP"

trap 'rm -f "$TP/.jdk.tar.gz" "$TP/ndk.zip" "$TP/platform.zip" "$TP/build-tools.zip"' EXIT

# Pinned toolchain releases. Every archive is verified against its published
# SHA-256 after the download and BEFORE it is extracted: the toolchains are
# executed during the build (javac, d8, aapt2, the NDK compiler), so an
# unverified download from a mutable URL would be a build-host code-execution
# path. To upgrade a release, change its URL and record the new archive's
# SHA-256 side by side.
JDK_RELEASE="17.0.21+2"
URL_JDK="https://github.com/adoptium/temurin17-binaries/releases/download/jdk-17.0.21.1%2B2/OpenJDK17U-jdk_x64_linux_hotspot_17.0.21.1_2.tar.gz"
SHA_JDK="0b0ac5eab6db6abaec68c9913bcddb31321e5da411c45073d520d9c125e6f7b4"
URL_NDK="https://dl.google.com/android/repository/android-ndk-r26b-linux.zip"
SHA_NDK="ad73c0370f0b0a87d1671ed2fd5a9ac9acfd1eb5c43a7fbfbd330f85d19dd632"
URL_PLATFORM="https://dl.google.com/android/repository/platform-34-ext7_r03.zip"
SHA_PLATFORM="16fdb74c55e59ae3ef52def135aec713508467bd56d7dabcd8c9be31fa8b20f3"
URL_BUILD_TOOLS="https://dl.google.com/android/repository/build-tools_r34-linux.zip"
SHA_BUILD_TOOLS="e858c4b60069d0431051b225d384413b1643e1289b00a4825aed347f25bd510f"
FYNE_VERSION="v1.7.2"

fetch() {
  local url="$1" dest="$2"
  echo "==> downloading $url"
  curl -fL --retry 3 -o "$dest" "$url"
}

# verify <file> <expected-sha256> <label> — fail loudly on any mismatch.
verify() {
  local file="$1" want="$2" label="$3" actual
  actual="$(
    if command -v sha256sum >/dev/null 2>&1; then
      sha256sum "$file" | awk '{print $1}'
    else
      shasum -a 256 "$file" | awk '{print $1}'
    fi)"
  if [ "$actual" != "$want" ]; then
    echo "error: sha256 mismatch for $label ($actual != $want)" >&2
    echo "       the downloaded archive does not match the pinned release - aborting" >&2
    exit 1
  fi
  echo "    sha256 ok ($label)"
}

# --- JDK (Temurin 17, pinned release) --------------------------------------------
if [ ! -x "$TP/jdk/bin/javac" ]; then
  rm -rf "$TP/jdk"
  mkdir -p "$TP/jdk"
  tmp="$TP/.jdk.tar.gz"
  fetch "$URL_JDK" "$tmp"
  verify "$tmp" "$SHA_JDK" "JDK ${JDK_RELEASE}"
  # the archive holds a single top-level directory (jdk-17.*); flatten it
  tar -xzf "$tmp" -C "$TP/jdk" --strip-components=1
  rm -f "$tmp"
fi

# --- NDK (r26b) -----------------------------------------------------------------
if [ ! -x "$TP/android/ndk/toolchains/llvm/prebuilt/linux-x86_64/bin/clang" ]; then
  tmp="$TP/ndk.zip"
  fetch "$URL_NDK" "$tmp"
  verify "$tmp" "$SHA_NDK" "NDK r26b"
  mkdir -p "$TP/android"
  unzip -q "$tmp" -d "$TP/android"
  rm -rf "$TP/android/ndk"
  mv "$TP/android/android-ndk-r26b" "$TP/android/ndk"
  rm -f "$tmp"
fi

# --- SDK platform (android.jar) ---------------------------------------------------
if [ ! -f "$TP/android/platforms/android-34/android.jar" ]; then
  tmp="$TP/platform.zip"
  fetch "$URL_PLATFORM" "$tmp"
  verify "$tmp" "$SHA_PLATFORM" "SDK platform 34"
  mkdir -p "$TP/android/platforms"
  unzip -q "$tmp" -d "$TP/android/platforms"   # extracts android-34/
  rm -f "$tmp"
fi

# --- build-tools (aapt2, d8) -------------------------------------------------------
if [ ! -x "$TP/android/build-tools/34.0.0/aapt2" ]; then
  tmp="$TP/build-tools.zip"
  fetch "$URL_BUILD_TOOLS" "$tmp"
  verify "$tmp" "$SHA_BUILD_TOOLS" "build-tools 34.0.0"
  mkdir -p "$TP/android/build-tools"
  unzip -q "$tmp" -d "$TP/android/build-tools"  # extracts android-14/
  rm -rf "$TP/android/build-tools/34.0.0"
  mv "$TP/android/build-tools/android-14" "$TP/android/build-tools/34.0.0"
  rm -f "$tmp"
fi

# --- fyne CLI -----------------------------------------------------------------------
# Migrate the module cache if an earlier version of this script used a
# non-hidden GOPATH (which would break `go build ./...` in this repo).
if [ -d "$TP/go" ] && [ ! -e "$TP/.gopath" ]; then
  mv "$TP/go" "$TP/.gopath"
fi
if [ ! -x "$TP/bin/fyne" ]; then
  rm -f "$TP/bin/fyne"
  GOPATH="$TP/.gopath" GOCACHE="$TP/.gocache" GOBIN="$TP/bin" \
    go install fyne.io/tools/cmd/fyne@"$FYNE_VERSION"
fi
# gomobile path-cache dir (checked by the CLI, non-fatal if absent)
mkdir -p "$TP/.gopath/pkg/gomobile"

echo
echo "Android toolchain ready:"
echo "  JDK:      $("$TP/jdk/bin/java" -version 2>&1 | head -1)"
echo "  NDK:      $TP/android/ndk"
echo "  platform: $TP/android/platforms/android-34/android.jar"
echo "  tools:    $TP/android/build-tools/34.0.0/aapt2"
echo "  fyne:     $("$TP/bin/fyne" version 2>&1 | head -1)"
