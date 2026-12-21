#!/usr/bin/env bash
#
# setup.sh - make this checkout self-sufficient for cross-platform builds.
#
# Two components:
#
#   go      - ensures a usable Go toolchain. The system Go on PATH is used
#             when it satisfies the go.mod requirement; otherwise a project-
#             local copy is downloaded from go.dev into ./third_party/.go
#             (dot-prefixed so package patterns like `go build ./...` never
#             descend into the toolchain's src/ tree). Nothing is installed
#             on the host system.
#
#   android - the Android APK toolchain (JDK, NDK, SDK platform, build-tools,
#             fyne CLI), delegated to ./build/setup-android.sh (already idempotent).
#
# Detection: both components are detected from their artifacts and you are
# asked before re-setting up something that is already present.
#
# Usage:
#   ./build/setup.sh                      detect + ask, set up what is missing
#   ./build/setup.sh --yes                don't ask; keep existing installs
#   ./build/setup.sh --force              re-download/re-run even if present
#   ./build/setup.sh --install-go         force a project-local Go even if the
#                                         system Go is usable
#   ./build/setup.sh --skip-android       only handle Go, never touch third_party
#
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
TP="$ROOT/third_party"
mkdir -p "$TP"
TMP_GO_JSON="$TP/.go.json"
TMP_GO_TARBALL=""

ASSUME_YES=0
FORCE=0
INSTALL_GO=0
SKIP_ANDROID=0
while [[ $# -gt 0 ]]; do
  case "$1" in
    --yes)         ASSUME_YES=1; shift ;;
    --force)       FORCE=1; shift ;;
    --install-go)  INSTALL_GO=1; shift ;;
    --skip-android) SKIP_ANDROID=1; shift ;;
    -h|--help)     grep '^# ' "$0" | sed 's/^# //'; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done

cleanup() { rm -f "$TMP_GO_JSON" "${TMP_GO_TARBALL:-}"; }
trap cleanup EXIT

fetch() { # fetch <url> <dest>
  local url="$1" dest="$2"
  echo "==> downloading $url"
  curl -fL --retry 3 -o "$dest" "$url"
}

# --- helpers -------------------------------------------------------------------

# version_ge A B  -> exit 0 if A >= B (numeric dot-separated comparison)
version_ge() {
  awk -v a="$1" -v b="$2" 'BEGIN {
    n = split(a, A, "."); m = split(b, B, ".");
    for (i = 1; i <= (n > m ? n : m); i++) {
      x = (i <= n ? A[i] + 0 : 0); y = (i <= m ? B[i] + 0 : 0);
      if (x > y) exit 0; if (x < y) exit 1
    }
    exit 0
  }'
}

# ask <prompt> <y|n>  -> exit 0 if yes. With --yes the default is taken.
ask() {
  local prompt="$1" def="$2" ans="" hint
  if [ "$ASSUME_YES" = 1 ]; then
    [ "$def" = "y" ]
    return
  fi
  if [ "$def" = "y" ]; then hint="Y/n"; else hint="y/N"; fi
  read -r -p "$prompt [$hint]: " ans || ans=""   # EOF (non-interactive) -> default
  case "$ans" in
    y|Y|yes|YES) return 0 ;;
    *)           [ "$def" = "y" ]
  esac
}

# numeric part of "go env GOVERSION" output, or nothing on failure
go_version_of() { # go_version_of <go-binary>
  local v
  v="$("$1" env GOVERSION 2>/dev/null | sed -E 's/^go//' || true)"
  v="$(printf '%s' "$v" | sed -E 's/^([0-9]+(\.[0-9]+)*).*/\1/')"
  [[ -n "$v" ]] && printf '%s' "$v"
  return 0
}

# go_stable <flat-json> <version>
# Prints "true"/"false": the stable flag of the entry for <version>. The
# go.dev index lists non-stable builds (release candidates and pre-releases
# are marked "stable": false) alongside stable ones; only stable releases are
# suitable for a toolchain install.
go_stable() {
  local flat="$1" v="$2" esc
  esc="${v//./\\.}"
  printf '%s' "$flat" \
    | grep -o "\"version\" *: *\"go${esc}\", *\"stable\" *: *\(true\|false\)" \
    | head -1 | grep -o 'true\|false' | tail -1
}

# pick_go_release <json-file> <required-min> <dl-os> <dl-arch>
# Prints "<version> <sha256>" for the newest stable release with an
# <os>-<arch> tarball that is >= the required minimum.
pick_go_release() {
  local json="$1" min="$2" goos="$3" goarch="$4"
  local flat v sha fn stable
  flat="$(tr -d '\n' < "$json")"
  # "version" fields appear in newest-first order; deduplicate to get releases
  while read -r v; do
    [ -z "$v" ] && continue
    version_ge "$v" "$min" || continue
    # Skip non-stable entries: the index may list a newer non-stable build
    # whose tarball already exists, and that one must not be installed.
    stable="$(go_stable "$flat" "$v")"
    [ "$stable" = "true" ] || continue
    fn="go${v}.${goos}-${goarch}.tar.gz"
    sha="$(printf '%s' "$flat" \
      | grep -o "{[^{}]*\"filename\" *: *\"${fn}\"[^{}]*}" \
      | grep -o '"sha256" *: *"[0-9a-f]\{64\}"' \
      | head -1 | sed -E 's/.*"([0-9a-f]{64})".*/\1/' || true)"
    if [ -n "$sha" ]; then
      printf '%s %s\n' "$v" "$sha"
      return 0
    fi
  done < <(printf '%s' "$flat" \
    | grep -o '"version" *: *"go[0-9][0-9.]*"' \
    | sed -E 's/.*"go([0-9.]+)"/\1/' | awk '!seen[$0]++')
  return 1
}

# --- component 1: Go toolchain ----------------------------------------------------

# Minimum version required by go.mod (e.g. "1.26.0")
GO_REQUIRED="$(sed -n 's/^go \([0-9][0-9.]*\).*/\1/p' "$ROOT/go.mod" | head -1)"
if [ -z "$GO_REQUIRED" ]; then
  echo "error: could not determine the go directive from go.mod" >&2
  exit 1
fi

LOCAL_GO_BIN="$TP/.go/bin/go"
SYSTEM_GO_BIN="$(command -v go || true)"
GO_BIN=""
GO_SOURCE=""
GO_VERSION=""

use_go() { # use_go <binary> <source-label>
  GO_BIN="$1"
  GO_SOURCE="$2"
  GO_VERSION="$(go_version_of "$1")"
  export PATH="$(dirname "$1"):$PATH"
}

if [ -n "$SYSTEM_GO_BIN" ] && version_ge "$(go_version_of "$SYSTEM_GO_BIN")" "$GO_REQUIRED" \
   && [ "$INSTALL_GO" = 0 ]; then
  use_go "$SYSTEM_GO_BIN" "system"
  echo "==> Go: using system Go ${GO_VERSION} at $GO_BIN (requirement: >= ${GO_REQUIRED})"
else
  local_ok=0
  local_ver=""
  if [ -x "$LOCAL_GO_BIN" ]; then
    local_ver="$(go_version_of "$LOCAL_GO_BIN")"
    if [ -n "$local_ver" ] && version_ge "$local_ver" "$GO_REQUIRED"; then
      local_ok=1
    fi
  fi

  do_install=1
  if [ "$local_ok" = 1 ]; then
    if [ "$FORCE" = 0 ] \
       && ! ask "==> Go: project-local Go ${local_ver} found at third_party/.go - re-install?" "n"; then
      do_install=0
    fi
  fi

  if [ "$do_install" = 1 ]; then
    # download target name from the host platform
    dl_os="$(uname -s | tr '[:upper:]' '[:lower:]')"
    host_machine="$(uname -m)"
    case "$dl_os" in
      linux|darwin|freebsd) : ;;
      *) echo "error: unsupported host OS '$dl_os' for a project-local Go install" >&2; exit 1 ;;
    esac
    case "$host_machine" in
      x86_64|amd64)  dl_arch="amd64" ;;
      aarch64|arm64) dl_arch="arm64" ;;
      *) echo "error: unsupported host arch '$host_machine' for a project-local Go install" >&2; exit 1 ;;
    esac

    fetch "https://go.dev/dl/?mode=json" "$TMP_GO_JSON"
    if ! pick="$(pick_go_release "$TMP_GO_JSON" "$GO_REQUIRED" "$dl_os" "$dl_arch")"; then
      echo "error: no stable Go release >= ${GO_REQUIRED} with a ${dl_os}-${dl_arch} tarball" >&2
      exit 1
    fi
    dl_version="${pick% *}"
    dl_sha="${pick#* }"

    url="https://go.dev/dl/go${dl_version}.${dl_os}-${dl_arch}.tar.gz"
    TMP_GO_TARBALL="$TP/.go.tar.gz"
    fetch "$url" "$TMP_GO_TARBALL"

    actual_sha="$(
      if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$TMP_GO_TARBALL" | awk '{print $1}'
      else
        shasum -a 256 "$TMP_GO_TARBALL" | awk '{print $1}'
      fi)"
    if [ "$actual_sha" != "$dl_sha" ]; then
      echo "error: sha256 mismatch for go${dl_version} (${actual_sha} != ${dl_sha})" >&2
      exit 1
    fi

    rm -rf "$TP/.go"
    tar -xzf "$TMP_GO_TARBALL" -C "$TP"
    rm -f "$TMP_GO_TARBALL"
    mv "$TP/go" "$TP/.go"

    use_go "$LOCAL_GO_BIN" "local (third_party/.go)"
    echo "==> Go: installed Go ${dl_version} at third_party/.go"
  else
    use_go "$LOCAL_GO_BIN" "local (third_party/.go)"
    echo "==> Go: keeping project-local Go ${GO_VERSION} at third_party/.go"
  fi
fi

# --- component 2: Android toolchain ------------------------------------------------

if [ "$SKIP_ANDROID" = 1 ]; then
  echo
  echo "==> Android: skipped (--skip-android)."
else
  ANDROID_MARKERS=(
    "$TP/jdk/bin/javac"
    "$TP/bin/fyne"
    "$TP/android/ndk/toolchains/llvm/prebuilt/linux-x86_64/bin/clang"
    "$TP/android/platforms/android-34/android.jar"
    "$TP/android/build-tools/34.0.0/aapt2"
  )
  android_ready=1
  for m in "${ANDROID_MARKERS[@]}"; do
    [ -e "$m" ] || { android_ready=0; break; }
  done

  run_android=1
  if [ "$android_ready" = 1 ] && [ "$FORCE" = 0 ]; then
    if ! ask "==> Android: toolchain already set up under ./third_party - re-run setup-android.sh?" "n"; then
      run_android=0
    fi
  elif [ "$android_ready" = 1 ]; then
    echo "==> Android: re-running setup-android.sh (forced)."
  else
    echo "==> Android: toolchain missing under ./third_party."
  fi

  if [ "$run_android" = 1 ]; then
    bash "$ROOT/build/setup-android.sh"
  else
    echo "==> Android: keeping existing toolchain."
  fi
fi

# --- summary -----------------------------------------------------------------------

echo
echo "Setup complete:"
echo "  Go:      Go ${GO_VERSION}  (${GO_SOURCE})"
if [ -x "$TP/bin/fyne" ]; then
  echo "  Android: ready (JDK/NDK/SDK/fyne under ./third_party)"
else
  echo "  Android: not set up (run ./build/setup-android.sh)"
fi
echo
echo "build.sh targets on this machine:"
echo "  core linux/amd64 + linux/arm64 : yes (pure Go, needs nothing else)"
if [ "$("$GO_BIN" env GOOS 2>/dev/null)" = "linux" ]; then
  native_arch="$("$GO_BIN" env GOARCH 2>/dev/null)"
  if command -v gcc >/dev/null 2>&1 || command -v cc >/dev/null 2>&1; then
    echo "  GUI linux/${native_arch} (native)  : yes (C compiler present)"
  else
    echo "  GUI linux/${native_arch} (native)  : no C compiler found"
  fi
  if command -v aarch64-linux-gnu-gcc >/dev/null 2>&1; then
    echo "  GUI linux/arm64 (cross)        : yes (aarch64-linux-gnu-gcc present)"
  else
    echo "  GUI linux/arm64 (cross)        : no - aarch64-linux-gnu-gcc not found (build.sh will skip it)"
  fi
fi
