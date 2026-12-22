#!/usr/bin/env bash
#
# build.sh - build self-contained umbralink binaries for Linux (amd64 + arm64).
#
# Each binary is the single unified app: headless server + console client,
# plus the Fyne GUI where built with it. The GUI needs CGO + the target's
# OpenGL/X11 libraries, so by default only amd64 is built with the GUI and
# arm64 is the pure-Go headless build (-tags nogui). --gui-arch extends the
# GUI to other archs (needs the matching C cross toolchain + GL/X11 dev
# libs); --no-gui drops the GUI everywhere. If a GUI build cannot be made
# for its target (no C compiler, missing GL/X11 libs), it falls back to
# headless.
#
# GUI builds additionally produce a portable AppImage
# (umbralink-<version>-<abi>.AppImage) that launches the binary in GUI mode
# and embeds the .desktop entry + icon — fully relocatable, no absolute
# paths. appimagetool is used if present on PATH, otherwise it is downloaded
# into ./third_party/.appimage. The AppImage is a launcher: like the bare
# GUI binary it still needs the system's OpenGL/X11 runtime libraries.
#
# Outputs (in ./dist):
#   umbralink-<os>-<arch>               unified binary (GUI when built with CGO)
#   umbralink-<os>-<arch>-headless      pure Go build without the GUI 
#                                       (deploy/client/setup.sh installs THIS one: 
#                                       the GUI binary cannot even start on machines
#                                       without the OpenGL/X11 runtime libraries)                                       
#   umbralink-<version>-<abi>.AppImage  portable GUI launcher (GUI builds),
#                                       .desktop entry + icon embedded
#
# Usage:
#   ./build/build.sh                    build amd64 (GUI + AppImage) + arm64 (headless)
#   ./build/build.sh --no-gui           pure-Go headless binaries only (no Fyne/CGO)
#   ./build/build.sh --no-appimage      bare binaries, no AppImage
#   ./build/build.sh --gui-arch both    build the GUI for every arch (cross toolchain needed)
#   ./build/build.sh --gui-arch none    same as --no-gui
#   ./build/build.sh --arch amd64       only build for the given arch (amd64|arm64|both)
#   ./build/build.sh --version 1.2.3    pin a specific version into the binary
#
set -euo pipefail

# --- configuration -----------------------------------------------------------

MODULE_VERSION="$(sed -n 's/.*Version = "\([^"]*\)".*/\1/p' internal/version/version.go | head -1 || true)"
VERSION=""
GUI_ARCHS="amd64"   # which archs attempt the (CGO) GUI build: amd64|arm64|both|none
APPIMAGE=1          # GUI builds produce a portable .AppImage launcher by default
# allow --version flag
while [[ $# -gt 0 ]]; do
  case "$1" in
    --version)      VERSION="$2"; shift 2 ;;
    --no-gui)       GUI_ARCHS="none"; shift ;;
    --no-appimage)  APPIMAGE=0; shift ;;
    --gui-arch)     GUI_ARCHS="$2"; shift 2 ;;
    --arch)         ARCH_ARG="$2"; shift 2 ;;
    -h|--help)  grep '^# ' "$0" | sed 's/^# //'; exit 0 ;;
    *) echo "unknown argument: $1" >&2; exit 2 ;;
  esac
done
VERSION="${VERSION:-${MODULE_VERSION:-0.1.0}}"
case "$VERSION" in
  *[!A-Za-z0-9._+-]*|'') echo "error: invalid --version '$VERSION'" >&2; exit 2 ;;
esac
case "$GUI_ARCHS" in
  amd64|arm64|both|none) ;;
  *) echo "invalid --gui-arch: $GUI_ARCHS (want amd64|arm64|both|none)" >&2; exit 2 ;;
esac
ARCH_ARG="${ARCH_ARG:-both}"

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$REPO_ROOT"
DIST="$REPO_ROOT/dist"
mkdir -p "$DIST"

NATIVE_OS="$(go env GOOS)"
NATIVE_ARCH="$(go env GOARCH)"

LD_FLAGS="-s -w -X github.com/zeront4e/umbralink/internal/version.Version=${VERSION}"

# --- build helpers -----------------------------------------------------------

# cc_for_arch <goarch> — print the C cross compiler for the target arch (or
# nothing if unavailable). Always returns 0 so it is safe under `set -e`.
cc_for_arch() {
  local c=""
  case "$1" in
    amd64) c="$(command -v x86_64-linux-gnu-gcc 2>/dev/null || command -v gcc 2>/dev/null || true)" ;;
    arm64) c="$(command -v aarch64-linux-gnu-gcc 2>/dev/null || true)" ;;
  esac
  printf '%s' "$c"
  return 0
}

# wants_gui <goarch> — true if this arch should attempt the CGO GUI build.
wants_gui() {
  case "$GUI_ARCHS" in
    none) return 1 ;;
    both) return 0 ;;
    *) [[ "$1" == "$GUI_ARCHS" ]] ;;
  esac
}

# build_bin <output> <goos> <goarch> <cgo:0|1> <tags> [cc]
build_bin() {
  local out="$1" goos="$2" goarch="$3" cgo="$4" tags="$5" cc="${6:-}"
  local -a env=( "GOOS=${goos}" "GOARCH=${goarch}" "CGO_ENABLED=${cgo}" )
  [[ -n "$cc" ]] && env+=( "CC=${cc}" )
  local -a tagargs=()
  [[ -n "$tags" ]] && tagargs=( -tags "$tags" )

  printf '  -> %-28s goos=%s goarch=%s cgo=%s tags=%s\n' "$(basename "$out")" "$goos" "$goarch" "$cgo" "${tags:-none}"
  # Return go build's own status: the caller keys the GUI/headless fallback and
  # the AppImage step off this, so a failed build must not be reported as OK.
  if ! env "${env[@]}" go build -trimpath "${tagargs[@]}" -ldflags "$LD_FLAGS" -o "$out" ./cmd/umbralink; then
    return 1
  fi
  printf '       %s  %s\n' "$(du -h "$out" | cut -f1)" "$out"
  return 0
}

# appimage_tool — locate appimagetool for creating .AppImage files: prefer
# PATH, then the copy downloaded into ./third_party/.appimage; download it
# from the upstream release if absent. Prints the path, or nothing if it
# cannot be obtained. Always returns 0 so it is safe under `set -e`.
#
# The downloaded copy is pinned to an exact release and verified against its
# published SHA-256 before it is made executable: appimagetool is a
# self-executing AppImage that runs during the build (here and in CI), so a
# tampered or substituted archive would be build-host code execution. To
# upgrade, change APPIMAGE_VERSION and record the new asset's SHA-256.
APPIMAGE_VERSION="1.9.1"
APPIMAGE_SHA256="ed4ce84f0d9caff66f50bcca6ff6f35aae54ce8135408b3fa33abfc3cb384eb0"

appimage_sha_ok() { # appimage_sha_ok <file> — exit 0 when the file's sha256 matches
  local actual
  if command -v sha256sum >/dev/null 2>&1; then
    actual="$(sha256sum "$1" | awk '{print $1}')"
  else
    actual="$(shasum -a 256 "$1" | awk '{print $1}')"
  fi
  [[ "$actual" == "$APPIMAGE_SHA256" ]]
}

appimage_tool() {
  local tool dl url
  tool="$(command -v appimagetool 2>/dev/null || true)"
  if [[ -z "$tool" ]]; then
    dl="$REPO_ROOT/third_party/.appimage/appimagetool-x86_64.AppImage"
    url="https://github.com/AppImage/appimagetool/releases/download/${APPIMAGE_VERSION}/appimagetool-x86_64.AppImage"
    if [[ -x "$dl" ]]; then
      # Re-verify a cached copy: it is executed, so its integrity is checked
      # on every build, not just when it was downloaded.
      if appimage_sha_ok "$dl"; then
        tool="$dl"
      else
        # Diagnostics MUST go to stderr: appimage_tool's stdout is the tool
        # path (captured by the caller), so a diagnostic on stdout would be
        # prepended to the path and passed to env as a command.
        echo "  !! cached appimagetool at ${dl} no longer matches the pinned release; re-downloading" >&2
        rm -f "$dl"
      fi
    fi
    if [[ -z "$tool" ]] && command -v curl >/dev/null 2>&1; then
      mkdir -p "$(dirname "$dl")"
      if curl -fsSL --retry 3 -o "$dl" "$url" 2>/dev/null && [[ -s "$dl" ]]; then
        if appimage_sha_ok "$dl"; then
          chmod +x "$dl"
          tool="$dl"
        else
          echo "  !! downloaded appimagetool sha256 does not match the pinned release; refusing to run it" >&2
          rm -f "$dl"
        fi
      else
        rm -f "$dl"
        echo "  !! could not download appimagetool from ${url}" >&2
      fi
    fi
  fi
  # stdout is the contract: print only the path (or nothing if unavailable).
  [[ -n "$tool" && -x "$tool" ]] && printf '%s' "$tool"
  return 0
}

# make_appimage <binary> <abi dir, e.g. x86_64> <output .AppImage> <icon file or ""> <appimagetool>
# Builds a portable AppImageType 2 AppImage that launches the binary in GUI
# mode, embedding the .desktop entry and the icon — no absolute paths, fully
# relocatable. Layout appimagetool expects: <base>.desktop and the icon file
# at the payload root, plus the <base>.AppImage metadata file that marks it
# as AppImageType 2 (DesktopEntry/IconName).
make_appimage() {
  local bin="$1" abidir="$2" out="$3" icon="$4" tool="$5"
  local base payload
  base="$(basename "$out" .AppImage)"
  payload="$DIST/.appimage-payload"
  rm -rf "$payload"
  mkdir -p "$payload/usr/bin" "$payload/usr/share/applications"
  install -m 755 "$bin" "$payload/usr/bin/umbralink"
  cat > "$payload/${base}.desktop" <<EOF
[Desktop Entry]
Type=Application
Name=umbralink
GenericName=WebTransport VPN
Comment=umbralink ${VERSION} client — loopback WebTransport over QUIC/HTTP3
Exec=umbralink
Icon=umbralink
Terminal=false
StartupNotify=true
Categories=Network;Security;
Keywords=vpn;webtransport;quic;privacy;
EOF
  cp "$payload/${base}.desktop" "$payload/usr/share/applications/umbralink.desktop"
  cat > "$payload/AppRun" <<'EOF'
#!/bin/sh
# umbralink AppImage entry point — launch the GUI client.
exec "${APPDIR}/usr/bin/umbralink" client "$@"
EOF
  chmod 755 "$payload/AppRun"
  # AppImageType 2 metadata + AppDir marker.
  : > "$payload/.DirEntry"
  {
    echo "MimeType=model.informations"
    echo "DesktopEntry=${base}.desktop"
    if [[ -n "$icon" && -f "$icon" ]]; then
      cp "$icon" "$payload/umbralink.png"
      echo "IconName=umbralink"
    else
      # appimagetool refuses desktop entries without an icon.
      sed -i '/^Icon=/d' "$payload/${base}.desktop"
    fi
  } > "$payload/${base}.AppImage"
  if ! env ARCH="$abidir" "$tool" "$payload" "$out" 2>&1 | tail -5; then
    echo "  !! appimagetool failed for $(basename "$out")"
    rm -rf "$payload"
    return 1
  fi
  rm -rf "$payload"
  if [[ ! -s "$out" ]]; then
    echo "  !! appimagetool reported success but produced no $(basename "$out")"
    rm -f "$out"
    return 1
  fi
  printf '       %s  %s\n' "$(du -h "$out" | cut -f1)" "$out"
}

# --- main --------------------------------------------------------------------

echo "umbralink build  version=${VERSION}  native=${NATIVE_OS}/${NATIVE_ARCH}  gui-for=${GUI_ARCHS}"
rm -f "$DIST"/umbralink-*

# The app icon, embedded into the AppImage.
ICON_FILE=""
if [[ -f "$REPO_ROOT/build/assets/umbralink-icon.png" ]]; then
  ICON_FILE="$REPO_ROOT/build/assets/umbralink-icon.png"
else
  echo "  -- build/assets/umbralink-icon.png not found; AppImages are icon-less"
fi

declare -a TARGETS=()
case "$ARCH_ARG" in
  amd64)  TARGETS=(linux/amd64) ;;
  arm64)  TARGETS=(linux/arm64) ;;
  both)   TARGETS=(linux/amd64 linux/arm64) ;;
  *) echo "invalid --arch: $ARCH_ARG (want amd64|arm64|both)" >&2; exit 2 ;;
esac

echo
echo "Unified binaries (server + console client + Fyne GUI):"
echo "---------------------------------------------------------"
for t in "${TARGETS[@]}"; do
  IFS=/ read -r goos goarch <<<"$t"
  out="$DIST/umbralink-${goos}-${goarch}"
  gui=0

  if wants_gui "$goarch"; then
    # The GUI needs CGO + the target's GL/X11 libraries. Use CGO when a C
    # compiler is available (native always, cross when present); otherwise
    # fall back to the pure-Go headless build.
    cc="$(cc_for_arch "$goarch")"
    if [[ -z "$cc" ]]; then
      echo "  -- ${goos}/${goarch}: no C toolchain found; building headless (-tags nogui)"
    elif build_bin "$out" "$goos" "$goarch" 1 "" "$cc"; then
      gui=1
    else
      echo "  !! ${goos}/${goarch} GUI build failed (missing target GL/X11 dev libraries?); falling back to headless"
    fi
  fi
  if [[ "$gui" != "1" ]]; then
    build_bin "$out" "$goos" "$goarch" 0 "nogui"
  else
    # The GUI binary is CGO and ldd-links libGL/libX11/libwayland: on a
    # headless box it cannot even run "version". Ship the pure-Go (nogui)
    # twin alongside it — deploy/client/setup.sh installs THIS one, so a
    # systemd client service works on a machine without the GL/X11 runtime
    # libraries.
    build_bin "$DIST/umbralink-${goos}-${goarch}-headless" "$goos" "$goarch" 0 "nogui"
  fi

  if [[ "$gui" == "1" && "$APPIMAGE" == "1" ]]; then
    # GUI builds get a portable AppImage (embedded .desktop + icon, no
    # absolute paths).
    case "$goarch" in
      amd64)  abidir="x86_64" ;;
      arm64)  abidir="aarch64" ;;
    esac
    tool="$(appimage_tool)"
    if [[ -z "$tool" || -z "$ICON_FILE" ]]; then
      echo "  -- ${goos}/${goarch}: appimagetool or icon unavailable; skipping the AppImage"
    elif ! make_appimage "$out" "$abidir" "$DIST/umbralink-${VERSION}-${abidir}.AppImage" "$ICON_FILE" "$tool"; then
      echo "  -- ${goos}/${goarch}: AppImage build failed"
    fi
  fi
done

echo
echo "Artifacts in: $DIST"
ls -1 "$DIST"
