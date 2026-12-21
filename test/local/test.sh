#!/usr/bin/env bash
#
# test.sh - automates README.md: one server + two headless
# clients on localhost, no ACME (ephemeral self-signed cert), with a
# server-owned HTTP stub (127.0.42.1:8000), a client-to-client HTTP stub
# (127.0.42.3:9001) and a UI/join-mechanism test: a third client (client-c,
# NOT pre-registered) connects through the secret join path (GUI window when
# a display is available, headless otherwise) and is approved via the web UI.
#
# Rebuilds ./dist via ./build/build.sh by default. Config, identities, logs
# and a report land in test/local/run/, and the server (web UI on
# http://127.0.0.1:7243/), clients and stubs are left RUNNING afterwards so
# you can interact with the services; stop them with
# ./test/local/test.sh --stop.
#
# Usage:
#   ./test/local/test.sh               run the scenario (rebuilds ./dist first)
#   ./test/local/test.sh --no-rebuild  skip ./build/build.sh, use the existing ./dist binary
#   ./test/local/test.sh --stop-after  stop the scenario after the checks finish
#   ./test/local/test.sh --auto-approve  approve client-c via the web UI API instead
#                                       of waiting for you to approve it in the browser
#   ./test/local/test.sh --no-gui      skip the client-c UI/join-mechanism test
#   ./test/local/test.sh --stop        stop the processes from the last run
#   ./test/local/test.sh --help
#
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"
RUN_DIR="$SCRIPT_DIR/run"
PIDFILE="$RUN_DIR/pids"

SERVER_IP=127.0.42.1   # server's loopback IP (first usable of 127.0.42.0/24)
CLIENT_A_IP=127.0.42.2
CLIENT_B_IP=127.0.42.3

REBUILD=1
STOP_AFTER=0
AUTO_APPROVE=0
NO_GUI=0
ACTION="run"
for arg in "$@"; do
  case "$arg" in
    --no-rebuild)   REBUILD=0 ;;
    --stop-after)   STOP_AFTER=1 ;;
    --auto-approve) AUTO_APPROVE=1 ;;
    --no-gui)       NO_GUI=1 ;;
    --stop)         ACTION="stop" ;;
    -h|--help) grep '^# ' "$0" | sed 's/^# //'; exit 0 ;;
    *) echo "unknown argument: $arg (see --help)" >&2; exit 2 ;;
  esac
done

# --- stop ----------------------------------------------------------------------

process_is_ours() {
  local pid="$1"
  kill -0 "$pid" 2>/dev/null || return 1
  if [ -d "/proc/$pid" ]; then
    [ "$(readlink "/proc/$pid/cwd" 2>/dev/null)" = "$RUN_DIR" ] || return 1
  fi
  return 0
}

alive_pids() {
  [ -f "$PIDFILE" ] || return 0
  local pid
  while read -r _ pid; do
    process_is_ours "$pid" && echo "$pid"
  done < "$PIDFILE"
}

stop_run() {
  if [ ! -f "$PIDFILE" ]; then
    echo "no previous run found ($PIDFILE missing)"
    return 0
  fi
  echo "stopping previous run:"
  while read -r name pid; do
    if ! process_is_ours "$pid"; then
      echo "  $name (pid $pid) not running (or stale pid reused by another process)"
      continue
    fi
    if kill "$pid" 2>/dev/null; then
      echo "  stopped $name (pid $pid)"
    else
      echo "  $name (pid $pid) not running"
    fi
  done < "$PIDFILE"
  sleep 1
  local pid
  for pid in $(alive_pids); do
    kill -9 "$pid" 2>/dev/null || true
  done
  echo "done. state kept in $RUN_DIR (removed on the next run)"
}

[ "$ACTION" = "stop" ] && { stop_run; exit 0; }

# --- preflight -------------------------------------------------------------------

if [ -n "$(alive_pids)" ]; then
  echo "a previous run is still active - stopping it first"
  stop_run
fi

for p in 8443 8000 9001 9002 7243; do
  if (exec 3<>"/dev/tcp/127.0.0.1/$p") 2>/dev/null; then
    echo "error: port $p is already in use (stop a previous run with: $0 --stop)" >&2
    exit 1
  fi
done
if command -v ss >/dev/null 2>&1 && ss -Hlun 2>/dev/null | grep -qE '[:.]8443[[:space:]]'; then
  echo "error: UDP port 8443 is already in use (stop a previous run with: $0 --stop)" >&2
  exit 1
fi

case "$(uname -m)" in
  x86_64|amd64)   ARCH=amd64 ;;
  aarch64|arm64)  ARCH=arm64 ;;
  *) echo "error: unsupported host arch $(uname -m) (build.sh targets linux/amd64 + linux/arm64)" >&2; exit 1 ;;
esac
BIN="$REPO_ROOT/dist/umbralink-linux-$ARCH"

if [ "$REBUILD" = 1 ]; then
  echo "== building (./build/build.sh) =="
  "$REPO_ROOT/build/build.sh"
fi
[ -x "$BIN" ] || { echo "error: $BIN not found (rerun without --no-rebuild, or run ./build/build.sh)" >&2; exit 1; }
command -v python3 >/dev/null || { echo "error: python3 is required for the HTTP stubs" >&2; exit 1; }

rm -rf "$RUN_DIR"
mkdir -p "$RUN_DIR"
cd "$RUN_DIR"
: > pids

on_error() {
  echo
  echo "!! local test FAILED (line $1) - state left in $RUN_DIR for inspection"
  echo "   stop the processes: $SCRIPT_DIR/test.sh --stop"
  exit 1
}
trap 'on_error $LINENO' ERR

echo "== umbralink local test =="
echo "repo:   $REPO_ROOT"
echo "binary: $BIN"

# --- identities -------------------------------------------------------------------

"$BIN" keygen -name client-a -password x -out client-a.json > keygen-a.log 2>&1
"$BIN" keygen -name client-b -password x -out client-b.json > keygen-b.log 2>&1
KEY_A="$(awk '/Public key:/ {print $3}' keygen-a.log)"
KEY_B="$(awk '/Public key:/ {print $3}' keygen-b.log)"
[ -n "$KEY_A" ] && [ -n "$KEY_B" ] || { echo "error: could not extract public keys from keygen output" >&2; exit 1; }

# --- server config ------------------------------------------------------------------

# The web UI only starts with a password file (there is no unauthenticated
# mode). Seed our own so the script can call its API: only the SHA-256 hash is
# stored, exactly like `umbralink server webui-secret`.
WEBUI_PASS="localtest-$RANDOM-$RANDOM"
printf '%s' "$WEBUI_PASS" | sha256sum | cut -d' ' -f1 > server-webui-secret.txt
chmod 600 server-webui-secret.txt
WEBUI_AUTH="admin:$WEBUI_PASS"

"$BIN" server init -config configuration.yml
"$BIN" server client add -name client-a -ip "$CLIENT_A_IP" -key "$KEY_A" -config configuration.yml
"$BIN" server client add -name client-b -ip "$CLIENT_B_IP" -key "$KEY_B" -config configuration.yml
"$BIN" server client list -config configuration.yml

cat >> configuration.yml <<'YAML'

services:
    - name: http
      owner: server
      description: "local test: HTTP stub on 127.0.0.1:8000 (server-owned)"
      ports:
        - port: 8000
          protocol: tcp
      access: [client-a]
    - name: web
      owner: client-b
      description: "local test: HTTP stub on 127.0.0.1:9001 (client-b-owned)"
      ports:
        - port: 9001
          protocol: tcp
    - name: udp-echo
      owner: client-b
      description: "local test: UDP echo on 127.0.0.1:9002 (client-b-owned, end-to-end sealed)"
      ports:
        - port: 9002
          protocol: udp
YAML

# --- HTTP stubs ------------------------------------------------------------------------

cat > stub.py <<'PY'
import http.server, sys

class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        body = sys.argv[1].encode()
        self.send_response(200)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *a):
        pass

http.server.HTTPServer(("127.0.0.1", int(sys.argv[2])), H).serve_forever()
PY

python3 stub.py 'SERVER-HTTP-OK
' 8000 > stub-8000.log 2>&1 &
echo "stub-8000 $!" >> pids
python3 stub.py 'CLIENT-B-OK
' 9001 > stub-9001.log 2>&1 &
echo "stub-9001 $!" >> pids

cat > udpstub.py <<'PY'
import socket, sys

# Records every datagram it receives to a file. UDP replies to the *consuming*
# local application have nowhere to go (the consumer's local listener discards
# the app's source address), so this proves the sealed datagram reached the
# owner's local service; the reply direction is spot-checked by the server-log
# plaintext check instead.
s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.bind(("127.0.0.1", 9002))
with open(sys.argv[1], "ab", buffering=0) as log:
    while True:
        data, addr = s.recvfrom(65535)
        log.write(data + b"\n")
PY

python3 udpstub.py udp-received.log > stub-9002.log 2>&1 &
echo "stub-9002 $!" >> pids

# --- server + clients ---------------------------------------------------------------------

"$BIN" server -config configuration.yml > server.log 2>&1 &
echo "server $!" >> pids

for _ in $(seq 1 40); do
  grep -q "listening on" server.log 2>/dev/null && break
  sleep 0.25
done
grep -q "listening on" server.log || { echo "error: server did not start; see $RUN_DIR/server.log" >&2; exit 1; }

"$BIN" client -headless -host 127.0.0.1 -port 8443 -insecure -password x \
  -identity client-a.json > client-a.log 2>&1 &
echo "client-a $!" >> pids
"$BIN" client -headless -host 127.0.0.1 -port 8443 -insecure -password x \
  -identity client-b.json -service web:9001/tcp,udp-echo:9002/udp > client-b.log 2>&1 &
echo "client-b $!" >> pids

echo "waiting for both clients to authenticate..."
for _ in $(seq 1 120); do
  if grep -q 'client "client-a" authenticated' server.log 2>/dev/null && \
     grep -q 'client "client-b" authenticated' server.log 2>/dev/null; then
    break
  fi
  sleep 0.25
done

# --- verify -----------------------------------------------------------------------------

FAILS=0
pass() { echo "  [PASS] $*"; }
fail() { echo "  [FAIL] $*"; FAILS=$((FAILS + 1)); }

check_curl() {  # <label> <url> <expected body>
  local label="$1" url="$2" expected="$3" body="" rc=0
  for _ in $(seq 1 40); do
    if body="$(curl -s --max-time 3 "$url" 2>/dev/null)"; then rc=0; else rc=$?; fi
    if [ "$rc" -eq 0 ] && [ "$body" = "$expected" ]; then
      pass "$label: curl $url -> \"$body\""
      return 0
    fi
    sleep 0.25
  done
  fail "$label: curl $url -> rc=$rc body=\"$body\" (want \"$expected\")"
}

check_udp_sealed() {  # <label> <ip> <port> <payload> <remote-log>
  local label="$1" ip="$2" port="$3" payload="$4" logfile="$5"
  : > "$logfile"
  for _ in $(seq 1 40); do
    python3 udpclient.py "$ip" "$port" 1 "$payload" >/dev/null 2>&1 || true
    if grep -qF "$payload" "$logfile" 2>/dev/null; then
      pass "$label: udp $ip:$port delivered through the sealed datagram path"
      return 0
    fi
    sleep 0.25
  done
  fail "$label: udp $ip:$port payload never arrived at the owner's local service"
}

check_fails() {  # <label> <url> - the request must NOT succeed
  local label="$1" url="$2" body="" rc=0
  for _ in $(seq 1 12); do
    if body="$(curl -s --max-time 3 "$url" 2>/dev/null)"; then rc=0; else rc=$?; fi
    if [ "$rc" -ne 0 ]; then
      pass "$label: curl $url failed as expected (rc=$rc)"
      return 0
    fi
    sleep 0.5
  done
  fail "$label: curl $url unexpectedly succeeded (body=\"$body\")"
}

check_log() {  # <label> <file> <fixed string>
  local label="$1" file="$2" needle="$3"
  if grep -qF "$needle" "$file" 2>/dev/null; then
    pass "$label"
  else
    fail "$label (missing \"$needle\" in $file)"
  fi
}

cat > udpclient.py <<'PY'
import socket, sys

s = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
s.sendto(sys.argv[4].encode(), (sys.argv[1], int(sys.argv[2])))
PY

echo
echo "Tunnel checks:"
check_curl "server-owned service"    "http://$SERVER_IP:8000/"  "SERVER-HTTP-OK"
check_curl "client-to-client (a->b)" "http://$CLIENT_B_IP:9001/" "CLIENT-B-OK"
check_udp_sealed "client-to-client UDP (a->b)" "$CLIENT_B_IP" 9002 "CLIENT-A-UDP-PING" udp-received.log

echo
echo "Log checks:"
check_log "server used generated self-signed cert (no ACME)" server.log \
  "using generated self-signed certificate; fingerprint="
check_log 'server: client "client-a" authenticated' server.log 'client "client-a" authenticated'
check_log 'server: client "client-b" authenticated' server.log 'client "client-b" authenticated'
check_log "client-a bound listener for client-b's service" client-a.log \
  "listening on $CLIENT_B_IP:9001"
check_log "client-a paired with client-b (end-to-end)" client-a.log \
  'paired with "client-b" (end-to-end encryption active)'
check_log "client-b paired with client-a (end-to-end)" client-b.log \
  'paired with "client-a" (end-to-end encryption active)'
if grep -qE "CLIENT-B-OK|CLIENT-A-UDP-PING" server.log 2>/dev/null; then
  fail "server log contains no client-to-client payload"
else
  pass "server log contains no client-to-client payload"
fi
if grep -q "bind .* failed" client-a.log client-b.log 2>/dev/null; then
  fail "no bind errors in client logs"
else
  pass "no bind errors in client logs"
fi

# --- join mechanism test (client-c) --------------------------------------------------------

echo
echo "Join mechanism test (client-c):"
if [ "$NO_GUI" = 1 ]; then
  echo "  skipped (--no-gui)"
else
  GUI_MODE=0
  if [ -n "${DISPLAY:-}" ]; then
    GUI_MODE=1
  else
    echo "  note: no display (\$DISPLAY unset) - using the headless client for the join test"
  fi

  # client-c is deliberately NOT registered in the config: its first connect
  # through the join path becomes a pending join request.
  "$BIN" keygen -name client-c -password x -out client-c.json > keygen-c.log 2>&1
  FP_C="$(awk '/Key fingerprint:/ {print $3}' keygen-c.log)"
  ID_C="$(awk '/Key ID:/ {print $3}' keygen-c.log)"
  PUB_C="$(awk '/Public key:/ {print $3}' keygen-c.log)"
  [ -n "$FP_C" ] && [ -n "$ID_C" ] && [ -n "$PUB_C" ] \
    || { echo "error: could not extract client-c fingerprint/key-id/public key from keygen output" >&2; exit 1; }

  JOIN_TOKEN="$(awk '/join-path:/ {print $2}' configuration.yml)"
  [ -n "$JOIN_TOKEN" ] || { echo "error: no join-path token in configuration.yml" >&2; exit 1; }
  JOIN_PATH="/umbralink/$JOIN_TOKEN"

  if [ "$GUI_MODE" = 1 ]; then
    echo "  launching the GUI client (auto-connects to the join path: $JOIN_PATH)"
    echo "  the GUI unlocks the identity non-interactively (-password x); its status bar"
    echo "  shows client-c's key ID, which the admin matches in the web UI to approve"
    "$BIN" client -host 127.0.0.1 -port 8443 -path "$JOIN_PATH" -insecure -password x \
      -identity client-c.json > client-c.log 2>&1 &
    echo "client-c $!" >> pids
  else
    echo "  launching the headless client against the join path: $JOIN_PATH"
    "$BIN" client -headless -host 127.0.0.1 -port 8443 -path "$JOIN_PATH" -insecure -password x \
      -identity client-c.json > client-c1.log 2>&1 &
    echo "client-c1 $!" >> pids
  fi

  echo "  waiting up to 5 min for the join request (key-id $ID_C) to appear in the web UI API..."
  JOIN_SEEN=0
  for _ in $(seq 1 1200); do
    if curl -s -u "$WEBUI_AUTH" --max-time 3 "http://127.0.0.1:7243/api/join-requests" 2>/dev/null \
       | grep -qF "\"fingerprint\":\"$FP_C\""; then
      JOIN_SEEN=1
      break
    fi
    sleep 0.25
  done
  if [ "$JOIN_SEEN" = 1 ]; then
    if [ "$GUI_MODE" = 1 ]; then
      pass "join request recorded (name client-c, key-id $ID_C - match it in the GUI status bar)"
    else
      pass "join request recorded (name client-c, key-id $ID_C)"
    fi
  else
    fail "join request recorded (key-id $ID_C never appeared in /api/join-requests within 5 min)"
  fi

  APPROVED=0
  if [ "$JOIN_SEEN" = 1 ]; then
    if [ "$AUTO_APPROVE" = 1 ]; then
      echo "  auto-approving via the web UI API (POST /api/join-requests/approve)..."
      APPROVE_OUT="$(curl -s -u "$WEBUI_AUTH" --max-time 5 -X POST \
        -H 'Content-Type: application/json' -H 'X-Umbralink-CSRF: umbralink' \
        -d "{\"fingerprint\":\"$FP_C\"}" "http://127.0.0.1:7243/api/join-requests/approve" || true)"
      APPROVED_IP="$(printf '%s' "$APPROVE_OUT" | sed -n 's/.*"ip":"\([^"]*\)".*/\1/p')"
      if printf '%s' "$APPROVE_OUT" | grep -q '"ok":true'; then
        APPROVED=1
        pass "join request approved via API (assigned ip $APPROVED_IP)"
      else
        fail "join request approved via API (response: $APPROVE_OUT)"
      fi
    else
      echo "  waiting up to 5 min for YOU to approve client-c in the web UI:"
      echo "    http://127.0.0.1:7243/   (join requests page; key-id $ID_C; password: $WEBUI_PASS)"
      echo "  (approving adds the key to configuration.yml; rejecting fails this check)"
      APPROVED=0
      REJECTED=0
      for _ in $(seq 1 1200); do
        if ! curl -s -u "$WEBUI_AUTH" --max-time 3 "http://127.0.0.1:7243/api/join-requests" 2>/dev/null \
             | grep -qF "\"fingerprint\":\"$FP_C\""; then
          if grep -qF "$PUB_C" configuration.yml; then
            APPROVED=1
          else
            REJECTED=1
          fi
          break
        fi
        sleep 0.25
      done
      if [ "$APPROVED" = 1 ]; then
        pass "join request approved (client-c's key is now in configuration.yml)"
      elif [ "$REJECTED" = 1 ]; then
        fail "join request approved (request disappeared but client-c's key is not in configuration.yml - it was rejected or expired instead)"
      else
        fail "join request approved (still pending after 5 min)"
      fi
    fi

    if [ "$APPROVED" = 1 ]; then
      if [ "$GUI_MODE" = 1 ]; then
        echo "  approved - now click Connect again in the GUI window (it does not auto-retry)"
        RECONNECT_ITERS=1200
      else
        echo "  approved - reconnecting with a fresh headless client..."
        "$BIN" client -headless -host 127.0.0.1 -port 8443 -path "$JOIN_PATH" -insecure -password x \
          -identity client-c.json > client-c2.log 2>&1 &
        echo "client-c2 $!" >> pids
        RECONNECT_ITERS=240
      fi
      AUTH_C=0
      for _ in $(seq 1 "$RECONNECT_ITERS"); do
        if grep -q 'client "client-c" authenticated' server.log 2>/dev/null; then
          AUTH_C=1
          break
        fi
        sleep 0.25
      done
      if [ "$AUTH_C" = 1 ]; then
        pass "client-c reconnected and authenticated (join flow complete)"
      else
        fail "client-c reconnected and authenticated (not in server.log within $((RECONNECT_ITERS / 4)) min)"
      fi
    fi
  fi
fi

# --- state report ------------------------------------------------------------------------

cp pids report-pids.txt
{
  echo "umbralink local test - $(date '+%Y-%m-%d %H:%M:%S %Z')"
  echo "repo:   $REPO_ROOT"
  echo "binary: $BIN"
  echo "result: $([ "$FAILS" -eq 0 ] && echo PASS || echo "FAIL ($FAILS check(s) failed)")"
  echo
  echo "state:"
  echo "  config:     configuration.yml"
  IDS="client-a.json, client-b.json"
  if [ -f client-c.json ]; then IDS="$IDS, client-c.json"; fi
  echo "  identities: $IDS"
  while read -r name pid; do
    if kill -0 "$pid" 2>/dev/null; then
      echo "  running:  $name (pid $pid) - log: $name.log"
    else
      echo "  stopped:  $name (pid $pid) - log: $name.log"
    fi
  done < pids
} | tee report.txt

echo
echo "Inspect the state (everything left running):"
echo "  run dir:    $RUN_DIR   (logs, config, identities, report.txt)"
echo "  try it:     curl http://$SERVER_IP:8000/      # -> SERVER-HTTP-OK"
echo "              curl http://$CLIENT_B_IP:9001/    # -> CLIENT-B-OK"
echo "              web UI:  http://127.0.0.1:7243/   (server admin UI; password: $WEBUI_PASS)"
echo "  stop it:    $SCRIPT_DIR/test.sh --stop"

if [ "$STOP_AFTER" = 1 ]; then
  echo
  stop_run
fi

[ "$FAILS" -eq 0 ] || exit 1
