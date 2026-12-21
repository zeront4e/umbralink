#!/usr/bin/env bash
#
# debug-android.sh - build, install, and run the umbralink Android APK on a
# device that is reachable over Wi-Fi ADB (developer options "Wireless
# debugging"). Interactive menu by default; every action is also available
# as a one-shot subcommand.
#
# The script uses `adb` from PATH, $ADB, or a project-local platform-tools
# download (third_party/.platform-tools - dot-prefixed so `./...` package
# patterns never descend into it).
#
# Usage:
#   ./build/debug-android.sh                      interactive menu
#   ./build/debug-android.sh state                device + app + APK status
#   ./build/debug-android.sh pair [ip:port]       adb pair (enter the 6-digit code)
#   ./build/debug-android.sh connect [ip:port]    adb connect
#   ./build/debug-android.sh build                ./build/build-android.sh
#   ./build/debug-android.sh install              adb install -r dist/umbralink.apk
#   ./build/debug-android.sh run                  launch the app
#   ./build/debug-android.sh launch               clear logs, launch, capture the
#                                                 startup window (app output + crash
#                                                 buffer) even if it crashes at once;
#                                                 saved to dist/umbralink-device-*.log
#   ./build/debug-android.sh stop                 force-stop the app
#   ./build/debug-android.sh logs                 follow ONLY new app-related log
#                                                 lines (clears buffers first, so
#                                                 you are not flooded with history)
#   ./build/debug-android.sh shell                adb shell
#   ./build/debug-android.sh uninstall            remove the app (wipes its data)
#   ./build/debug-android.sh devices              adb devices
#   Options:
#     -s SERIAL      target a specific adb device (default: auto-pick)
#     -h, --help     this help
#
# Wi-Fi pairing flow (Android 11+): on the device open
# Settings -> Developer options -> Wireless debugging -> "Pair device with
# pairing code", then:
#   ./build/debug-android.sh pair 192.168.1.20:37123     (enter the code)
#   ./build/debug-android.sh connect 192.168.1.20:44021  (port from the main screen)
#
set -uo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
APK="$ROOT/dist/umbralink.apk"
PKG="io.umbralink"
ACTIVITY="org.golang.app.GoNativeActivity"
# logcat lines that belong to (or talk about) this app: the package, the Go
# runtime output tags (go.umbralink / go.fyne...), the native activity, and
# the generic crash markers.
APP_LOG_FILTER='umbralink|GoNativeActivity|AndroidRuntime|FATAL|fyne'
TOOLS_DIR="$ROOT/third_party/.platform-tools"
# Pinned platform-tools release (adb is executed against the device from this
# script, so the download is verified against its published SHA-256 before
# use; a mismatch aborts). To upgrade, change the version and record the new
# archives' checksums side by side.
PT_VERSION="37.0.3"
case "$(uname -s)" in
  Darwin) AARCHIVE="platform-tools_r${PT_VERSION}-darwin.zip"
          ASHA="df21339b9371fef9b19264404338dc686f59a88a1dce634b963da344909001d6" ;;
  *)      AARCHIVE="platform-tools_r${PT_VERSION}-linux.zip"
          ASHA="214548146cadb2ca3508143d8a1d4be4c59de5bb837253e3ede89ed74cf450d1" ;;
esac

#--- colors (only on a TTY) ---------------------------------------------------
if [ -t 1 ] && [ -t 2 ]; then
  R=$'\033[31m' G=$'\033[32m' Y=$'\033[33m' C=$'\033[36m' B=$'\033[1m' N=$'\033[0m'
else
  R="" G="" Y="" C="" B="" N=""
fi

ADB_BIN=""
SERIAL="${SERIAL:-}"

#--- adb discovery / download -------------------------------------------------
# file_sha256 <file> — the file's SHA-256 hex digest (sha256sum, shasum fallback).
file_sha256() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1" | awk '{print $1}'
  else
    shasum -a 256 "$1" | awk '{print $1}'
  fi
}

find_adb() {
  if [ -n "${ADB:-}" ] && [ -x "${ADB}" ]; then printf '%s' "${ADB}"; return 0; fi
  if p="$(type -P adb 2>/dev/null)"; then printf '%s' "$p"; return 0; fi  # type -P: real binary, skips the adb() helper below
  if [ -x "$TOOLS_DIR/platform-tools/adb" ]; then printf '%s' "$TOOLS_DIR/platform-tools/adb"; return 0; fi
  return 1
}

ensure_adb() {
  if ADB_BIN="$(find_adb)"; then return 0; fi
  echo "==> adb not found, downloading platform-tools into third_party/.platform-tools"
  command -v curl >/dev/null || { echo "error: curl is required to download adb" >&2; return 1; }
  command -v unzip >/dev/null || { echo "error: unzip is required to extract adb" >&2; return 1; }
  mkdir -p "$TOOLS_DIR"
  local zip="$TOOLS_DIR/.platform-tools.zip" sha
  curl -fsSL --retry 3 -o "$zip" "https://dl.google.com/android/repository/$AARCHIVE" || return 1
  sha="$(file_sha256 "$zip")"
  if [ "$sha" != "$ASHA" ]; then
    echo "error: sha256 mismatch for $AARCHIVE ($sha != $ASHA)" >&2
    rm -f "$zip"
    return 1
  fi
  unzip -q -o "$zip" -d "$TOOLS_DIR" || return 1
  rm -f "$zip"
  chmod +x "$TOOLS_DIR/platform-tools/adb" 2>/dev/null
  ADB_BIN="$TOOLS_DIR/platform-tools/adb"
}

adb()  { "$ADB_BIN" "$@"; }
adbs() { if [ -n "$SERIAL" ]; then adb -s "$SERIAL" "$@"; else adb "$@"; fi; }

#--- device selection ---------------------------------------------------------
pick_device() {
  local dev n i choice d
  dev="$(adb devices 2>/dev/null | awk 'NR>1 && $2=="device"{print $1}')"
  if [ -z "$dev" ]; then SERIAL=""; return 1; fi
  if [ -n "$SERIAL" ]; then return 0; fi
  local -a list=()
  while IFS= read -r d; do list+=("$d"); done <<< "$dev"
  n=${#list[@]}
  if [ "$n" -eq 1 ]; then SERIAL="${list[0]}"; return 0; fi
  echo "multiple devices connected - pick one:"
  i=1
  for d in "${list[@]}"; do printf '  %d. %s\n' "$i" "$d"; i=$((i+1)); done
  choice=""
  read -rp "device> " choice || return 0
  if [[ "$choice" =~ ^[0-9]+$ ]] && [ "$choice" -ge 1 ] && [ "$choice" -le "$n" ]; then
    SERIAL="${list[$((choice-1))]}"
  fi
}

ensure_device() {
  if ! pick_device; then
    echo "${R}no device connected${N} - pair/connect first (menu: 2 / 3)"
    return 1
  fi
}

#--- app state -----------------------------------------------------------------
installed_version() { adbs shell dumpsys package "$PKG" 2>/dev/null | grep -o 'versionName=[^[:space:]]*' | head -n1 | cut -d= -f2; }
app_pid()           { adbs shell pidof "$PKG" 2>/dev/null | tr -d '\r'; }

age_of() {
  local now ts s
  now="$(date +%s)"
  ts="$(stat -c %Y "$1" 2>/dev/null || stat -f %m "$1" 2>/dev/null)" || { echo "?"; return; }
  s=$((now - ts))
  [ "$s" -lt 0 ] && { echo "?"; return; }
  if   [ "$s" -lt 60 ];   then echo "${s}s ago"
  elif [ "$s" -lt 3600 ]; then echo "$((s/60))m ago"
  elif [ "$s" -lt 86400 ]; then echo "$((s/3600))h ago"
  else echo "$((s/86400))d ago"
  fi
}

show_state() {
  local v pid devs
  echo "${B}adb:      ${N}$ADB_BIN ($("$ADB_BIN" version 2>/dev/null | awk 'NR==1{print $NF}'))"
  devs="$(adb devices 2>/dev/null | awk 'NR>1 && NF>=2')"
  if [ -z "$devs" ]; then
    echo "${B}devices:  ${N}${R}none connected${N} - enable Wireless debugging on the device, then pair/connect"
  else
    echo "${B}devices:  ${N}"
    while IFS= read -r d; do
      local mark="  "
      [ "${d%%[[:space:]]*}" = "$SERIAL" ] && mark="${B}> ${N}"
      echo "$mark$d"
    done <<< "$devs"
  fi
  if [ -f "$APK" ]; then
    echo "${B}apk:      ${N}$APK (${B}built $(age_of "$APK")${N})"
  else
    echo "${B}apk:      ${N}${Y}not built - run build${N}"
  fi
  if [ -n "$SERIAL" ]; then
    v="$(installed_version)"
    if [ -n "$v" ]; then echo "${B}app:      ${N}${G}installed${N} (versionName=$v)"
    else echo "${B}app:      ${N}${Y}not installed${N}"; fi
    pid="$(app_pid)"
    if [ -n "$pid" ]; then echo "${B}running:  ${N}${G}yes${N} (pid $pid)"
    else
      echo "${B}running:  ${N}no"
      echo "${B}hint:     ${N}use launch (menu 8) to clear logs, start the app, and capture its startup window"
    fi
  fi
}

status_line() {
  local out v pid
  if [ -n "$SERIAL" ]; then out="device: ${G}$SERIAL${N}"
  else out="device: ${R}none${N}"; fi
  if [ -f "$APK" ]; then out+="   |   apk: ${G}ready${N}"
  else out+="   |   apk: ${Y}not built${N}"; fi
  if [ -n "$SERIAL" ]; then
    v="$(installed_version)"; pid="$(app_pid)"
    if [ -n "$v" ]; then out+="   |   app: ${G}v$v${N}"
    else out+="   |   app: ${Y}not installed${N}"; fi
    if [ -n "$pid" ]; then out+="   |   ${G}running${N} (pid $pid)"
    else out+="   |   ${Y}stopped${N}"; fi
  fi
  echo "$out"
}

#--- actions --------------------------------------------------------------------
act_pair() {
  local ipport="${1:-}"
  if [ -z "$ipport" ]; then
    echo "on the device: Settings -> Developer options -> Wireless debugging -> Pair device with pairing code"
    read -rp "pair address (ip:port)> " ipport || return
  fi
  [ -n "$ipport" ] || return
  adb pair "$ipport"
  local connect
  connect=""
  read -rp "connect address (ip:port, from the main Wireless debugging screen)> " connect
  if [ -n "$connect" ]; then adb connect "$connect"; fi
  pick_device
}

act_connect() {
  local ipport="${1:-}"
  if [ -z "$ipport" ]; then
    read -rp "connect address (ip:port)> " ipport || return
  fi
  [ -n "$ipport" ] || return
  adb connect "$ipport"
  pick_device
}

act_build()     { ( cd "$ROOT" && ./build/build-android.sh ); }
act_install() {
  [ -f "$APK" ] || { echo "${R}no $APK - build first (menu: 4)${N}"; return; }
  ensure_device || return
  adbs install -r "$APK"
}
act_run() {
  ensure_device || return
  adbs shell am start -n "$PKG/$ACTIVITY"
}
act_stop() {
  ensure_device || return
  adbs shell am force-stop "$PKG"
}
act_uninstall() {
  ensure_device || return
  adbs uninstall "$PKG"
  echo "uninstalled (identity.json and settings were removed with the app data)"
}
act_logs() {
  ensure_device || return
  local pid
  pid="$(app_pid)"
  clear_logcat
  if [ -n "$pid" ]; then
    echo "following the app (pid $pid) - only NEW lines (buffers cleared). Ctrl+C returns to the menu"
    adbs logcat -v threadtime --pid "$pid"
  else
    echo "app not running - following only NEW app-related lines (buffers cleared). Ctrl+C returns to the menu"
    adbs logcat -v threadtime -b main,system,crash | grep --line-buffered -Ei "$APP_LOG_FILTER"
  fi
}

clear_logcat() { adbs logcat -b all -c 2>/dev/null || adbs logcat -c 2>/dev/null || true; }

# launch: clear logs, start the app, then capture its startup window even if
# the process dies before we can grab it - saved to a file and printed.
act_launch() {
  ensure_device || return
  local pid i p out lines
  echo "clearing logcat buffers, launching $PKG ..."
  clear_logcat
  adbs shell am start -n "$PKG/$ACTIVITY"
  pid=""
  for ((i = 0; i < 25; i++)); do
    pid="$(app_pid)"
    [ -n "$pid" ] && break
    sleep 0.2
  done
  sleep 1.5  # give a startup crash time to reach the log buffers
  p="$(app_pid)"
  out="$ROOT/dist/umbralink-device-$(date '+%Y%m%d-%H%M%S').log"
  mkdir -p "$ROOT/dist"
  {
    echo "== umbralink launch capture - $(date) - device $SERIAL =="
    echo "cpu abi:   $(adbs shell getprop ro.product.cpu.abi 2>/dev/null | tr -d '\r')"
    echo "page size: $(adbs shell getconf PAGE_SIZE 2>/dev/null | tr -d '\r')"
    echo
    if [ -n "$pid" ]; then
      echo "== app output (pid $pid; includes Go stdout/stderr) =="
      adbs logcat -d -v threadtime --pid "$pid" 2>/dev/null || true
      echo
    else
      echo "== app-related lines (main buffer; pid died before it could be read) =="
      adbs logcat -d -v threadtime -b main 2>/dev/null | grep -Ei "$APP_LOG_FILTER" || echo "(none)"
      echo
    fi
    echo "== crash buffer =="
    adbs logcat -d -v threadtime -b crash 2>/dev/null || echo "(none)"
    echo
    echo "== system lines mentioning umbralink =="
    adbs logcat -d -v threadtime -b system 2>/dev/null | grep -i 'umbralink' || echo "(none)"
  } > "$out" 2>&1
  lines="$(wc -l < "$out")"
  if [ "$lines" -gt 300 ]; then
    echo "capture has $lines lines - showing the last 150 (full capture: $out)"
    tail -n 150 "$out"
  else
    cat "$out"
  fi
  echo
  if [ -n "$p" ]; then
    echo "${G}app is running${N} (pid $p)"
  else
    echo "${R}app died during startup${N} - full capture: $out"
    echo "common causes:"
    echo "  - x86/x86_64 emulator (this APK is arm64-v8a only)"
    echo "  - 16 KB page-size device (Android 15/16) with a .so lacking 16 KB alignment"
    echo "  - GPU without OpenGL ES 3.0 support (Fyne requirement)"
    echo "  - Go panic at startup (look in 'app output' above)"
  fi
}
act_shell() {
  ensure_device || return
  adbs shell
}

#--- interactive menu -------------------------------------------------------------
pause() {
  [ -t 0 ] || return
  read -rp "-- press enter to continue -- " _
}

run_menu() {
  local is_tty=0; [ -t 0 ] && [ -t 1 ] && is_tty=1
  # Ctrl+C never kills the script: during `read` it just re-prompts, and
  # foreground children (logcat, adb shell) die on their own from the same SIGINT.
  trap 'INT_SENT=1' INT
  while true; do
    pick_device
    [ "$is_tty" -eq 1 ] && clear
    echo "${B}${C}umbralink - android debug${N}"
    status_line
    echo
    echo "  ${B}1${N}) state            ${B}4${N}) build apk        ${B}7${N}) stop app"
    echo "  ${B}2${N}) pair device      ${B}5${N}) install apk      ${B}8${N}) launch (debug capture)"
    echo "  ${B}3${N}) connect device   ${B}6${N}) run app          ${B}9${N}) logs (follow)"
    echo "  ${B}0${N}) adb shell        ${B}u${N}) uninstall app    ${B}q${N}) quit"
    local choice rc=0
    read -rp "> " choice || rc=$?
    [ "$rc" -ge 128 ] && continue      # Ctrl+C while at the prompt
    [ "$rc" -ne 0 ] && break           # EOF
    case "$choice" in
      1) show_state;      pause ;;
      2) act_pair;        pause ;;
      3) act_connect;     pause ;;
      4) act_build;       pause ;;
      5) act_install;     pause ;;
      6) act_run;         pause ;;
      7) act_stop;        pause ;;
      8) act_launch;      pause ;;
      9) act_logs         ;;
      u|U) act_uninstall; pause ;;
      0) act_shell        ;;
      q|Q|quit) break ;;
      *) echo "unknown option"; pause ;;
    esac
  done
  trap - INT
  echo "bye"
}

#--- main ---------------------------------------------------------------------------
usage() { grep '^# ' "$0" | sed 's/^# //;s/^#//'; }

while [ $# -gt 0 ]; do
  case "$1" in
    -s|--serial) SERIAL="${2:?-s needs a value}"; shift 2 ;;
    -h|--help)   usage; exit 0 ;;
    *)           break ;;
  esac
done
CMD="${1:-menu}"
[ $# -gt 0 ] && shift

ensure_adb || exit 1

case "$CMD" in
  state)     pick_device; show_state ;;
  devices)   adb devices ;;
  pair)      act_pair "$@" ;;
  connect)   act_connect "$@" ;;
  build)     act_build ;;
  install)   act_install ;;
  run)       act_run ;;
  launch)    act_launch ;;
  stop)      act_stop ;;
  logs)      act_logs ;;
  shell)     act_shell ;;
  uninstall) act_uninstall ;;
  menu|"")   run_menu ;;
  *)         echo "unknown command: $CMD" >&2; usage; exit 2 ;;
esac
