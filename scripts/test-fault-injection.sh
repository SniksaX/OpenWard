#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

pass() {
  echo "PASS: $*"
}

mkdir -p "$temporary/bin" "$temporary/home"
export HOME="$temporary/home"
export PATH="$temporary/bin:$PATH"
export FAKE_SYSTEMCTL_LOG="$temporary/systemctl.log"
export FAKE_SUDO_LOG="$temporary/sudo.log"
export FAKE_CURL_LOG="$temporary/curl.log"
export FAKE_JOURNALCTL_LOG="$temporary/journalctl.log"
export FAKE_SLEEP_LOG="$temporary/sleep.log"
export FAKE_IP_LOG="$temporary/ip.log"
export FAKE_WG_LOG="$temporary/wg.log"
export FAKE_WG_QUICK_LOG="$temporary/wg-quick.log"
export FAKE_WG_CONF_LOG="$temporary/wg-setconf.conf"
# One ordered log of the ip, wg, query_range and ping calls.
export FAKE_EVENTS_LOG="$temporary/events.log"
# The fake ip keeps one file per existing clone namespace or veth here.
export FAKE_CLONE_STATE="$temporary/clone-state"
mkdir -p "$FAKE_CLONE_STATE"
: >"$FAKE_EVENTS_LOG"
: >"$FAKE_SYSTEMCTL_LOG"
: >"$FAKE_SUDO_LOG"
: >"$FAKE_CURL_LOG"
: >"$FAKE_JOURNALCTL_LOG"
: >"$FAKE_SLEEP_LOG"
: >"$FAKE_IP_LOG"
: >"$FAKE_WG_LOG"
: >"$FAKE_WG_QUICK_LOG"

reset_logs() {
  : >"$FAKE_SYSTEMCTL_LOG"
  : >"$FAKE_SUDO_LOG"
  : >"$FAKE_CURL_LOG"
  : >"$FAKE_JOURNALCTL_LOG"
  : >"$FAKE_SLEEP_LOG"
  : >"$FAKE_IP_LOG"
  : >"$FAKE_WG_LOG"
  : >"$FAKE_WG_QUICK_LOG"
  : >"$FAKE_EVENTS_LOG"
  rm -f "$FAKE_CLONE_STATE"/*
  rm -f "$FAKE_WG_CONF_LOG"
}

cat >"$temporary/bin/systemctl" <<'FAKE'
#!/usr/bin/env bash
printf 'systemctl %s\n' "$*" >>"${FAKE_SYSTEMCTL_LOG:?}"
if [[ "${1:-}" == "is-active" ]]; then
  for arg in "$@"; do
    if [[ -n "${FAKE_INACTIVE:-}" && "$arg" == "$FAKE_INACTIVE" ]]; then
      exit 3
    fi
  done
fi
exit 0
FAKE
chmod +x "$temporary/bin/systemctl"

cat >"$temporary/bin/sudo" <<'FAKE'
#!/usr/bin/env bash
printf 'sudo %s\n' "$*" >>"${FAKE_SUDO_LOG:?}"
exec "$@"
FAKE
chmod +x "$temporary/bin/sudo"

cat >"$temporary/bin/curl" <<'FAKE'
#!/usr/bin/env bash
printf 'curl %s\n' "$*" >>"${FAKE_CURL_LOG:?}"
if [[ "$*" == *"/api/v1/query_range"* ]]; then
  echo "collect" >>"${FAKE_EVENTS_LOG:?}"
fi
value="${FAKE_LAB_VERIFY_VALUE:-1}"
if [[ "$*" == *"openward_peer_endpoint_flaps_total"* ]]; then
  if [[ "${FAKE_LAB_FLAPS_FAIL:-0}" == "1" ]]; then
    exit 22
  fi
  value="${FAKE_LAB_FLAPS_VALUE:-$value}"
fi
out=""
while [[ $# -gt 0 ]]; do
  case "$1" in
    -o)
      out="$2"
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done
if [[ -z "$out" ]]; then
  echo "curl stub: -o is required" >&2
  exit 2
fi
url=""
for arg in "$@"; do
  case "$arg" in
    http://*|https://*) url="$arg" ;;
  esac
done
if [[ "$url" == *"/api/v1/query_range"* ]]; then
  printf '%s\n' '{"status":"success","data":{"resultType":"matrix","result":[]}}' >"$out"
else
  printf '{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"%s"]}]}}\n' "$value" >"$out"
fi
FAKE
chmod +x "$temporary/bin/curl"

cat >"$temporary/bin/journalctl" <<'FAKE'
#!/usr/bin/env bash
printf 'journalctl %s\n' "$*" >>"${FAKE_JOURNALCTL_LOG:?}"
if [[ "${FAKE_JOURNAL_ACCESS_DENIED:-0}" == "1" ]]; then
  printf '%s\n' 'No journal files were opened due to insufficient permissions.' >&2
  exit "${FAKE_JOURNAL_ACCESS_DENIED_EXIT:-1}"
fi
if [[ "${FAKE_JOURNAL_FAIL:-0}" == "1" ]]; then
  printf '%s\n' 'journalctl: simulated failure' >&2
  exit 1
fi
if [[ "${FAKE_JOURNAL_EMPTY:-0}" == "1" ]]; then
  exit 0
fi
if [[ "$*" == *"-o json"* ]]; then
  printf '%s\n' \
    '{"__REALTIME_TIMESTAMP":"1700000000000000","MESSAGE":"wardbell line one"}' \
    '{"__REALTIME_TIMESTAMP":"1700000001000000","MESSAGE":"wardbell line two"}'
else
  printf 'wardbell line one\nwardbell line two\n'
fi
FAKE
chmod +x "$temporary/bin/journalctl"

cat >"$temporary/bin/sleep" <<'FAKE'
#!/usr/bin/env bash
printf 'sleep %s\n' "$*" >>"${FAKE_SLEEP_LOG:?}"
if [[ "${FAKE_SLEEP_FAST:-0}" == "1" ]]; then
  exit 0
fi
if [[ "$1" == *.* ]]; then
  exec /bin/sleep "$@"
fi
if [[ "${FAKE_SLEEP_REAL:-0}" == "1" ]]; then
  exec /bin/sleep "$@"
fi
exit 0
FAKE
chmod +x "$temporary/bin/sleep"

cat >"$temporary/bin/hostname" <<'FAKE'
#!/usr/bin/env bash
printf '%s\n' "${FAKE_HOSTNAME:-vps-ded0d41e}"
FAKE
chmod +x "$temporary/bin/hostname"

cat >"$temporary/bin/ip" <<'FAKE'
#!/usr/bin/env bash
printf 'ip %s\n' "$*" >>"${FAKE_IP_LOG:?}"
printf 'ip %s\n' "$*" >>"${FAKE_EVENTS_LOG:?}"
if [[ -n "${FAKE_IP_FAIL_ON:-}" && "$*" == *"$FAKE_IP_FAIL_ON"* ]]; then
  exit 2
fi
case "$*" in
  "netns add ow-lab-clone") : >"$FAKE_CLONE_STATE/namespace"; exit 0 ;;
  "netns del ow-lab-clone") rm -f "$FAKE_CLONE_STATE/namespace"; exit 0 ;;
  "netns exec ow-lab-clone true") [[ -e "$FAKE_CLONE_STATE/namespace" ]]; exit ;;
  "link add ow-vclone type veth peer name ow-vclone-ns") : >"$FAKE_CLONE_STATE/veth"; exit 0 ;;
  "link del ow-vclone") rm -f "$FAKE_CLONE_STATE/veth"; exit 0 ;;
  "link show dev ow-vclone") [[ -e "$FAKE_CLONE_STATE/veth" ]]; exit ;;
  "-4 route show table all")
    printf 'default via 192.0.2.1 dev eth0\n10.200.200.0/24 dev wg0 proto kernel scope link\n'
    printf '%s' "${FAKE_HOST_ROUTES:-}"
    exit 0
    ;;
esac
if [[ "${1:-}" == "route" && "${2:-}" == "get" ]]; then
  bad_marker="${FAKE_ROUTE_BAD_MARKER:-${FAKE_ROUTE_BAD_ON_NETNS_ADD:-}}"
  if [[ "${FAKE_ROUTE_BAD:-0}" == "1" ]] || [[ -n "$bad_marker" && -e "$bad_marker" ]]; then
    echo "10.200.200.2 dev eth0 src 10.0.0.5 uid 0"
  else
    echo "10.200.200.2 dev ${FAKE_LAB_IFACE:-wg0} src 10.200.200.1 uid 0"
  fi
  exit 0
fi
if [[ "$*" == "-o addr show" ]]; then
  printf '1: lo    inet 127.0.0.1/8 scope host lo\n'
  printf '2: %s    inet 10.200.200.1/24 scope global %s\n' "${FAKE_LAB_IFACE:-wg0}" "${FAKE_LAB_IFACE:-wg0}"
  if [[ -n "${FAKE_HOST_ADDRESS:-}" ]]; then
    printf '3: eth1    inet %s scope global eth1\n' "$FAKE_HOST_ADDRESS"
  fi
  exit 0
fi
if [[ "$*" == *"-n ow-lab-guest -o -4 addr show dev wg"* ]]; then
  printf '6: wg    inet %s/24 scope global wg\n' "${FAKE_GUEST_IP:-10.200.200.200}"
  exit 0
fi
if [[ "$*" == *"-n ow-lab-gamer -o -4 addr show dev wg"* ]]; then
  printf '7: wg    inet %s/24 scope global wg\n' "${FAKE_GAMER_IP:-10.200.200.150}"
  exit 0
fi
if [[ "$*" == *"-n ow-lab-employee -o -4 addr show dev wg"* ]]; then
  printf '8: wg    inet %s/24 scope global wg\n' "${FAKE_EMPLOYEE_IP:-10.200.200.100}"
  exit 0
fi
if [[ "$*" == *"-n ow-lab-server -o -4 addr show dev wg"* ]]; then
  printf '9: wg    inet %s/24 scope global wg\n' "${FAKE_SERVER_IP:-10.200.200.50}"
  exit 0
fi
if [[ "$*" == *"-n ow-lab-admin -o -4 addr show dev ow-veth-1-ns"* ]]; then
  printf '7: ow-veth-1-ns    inet %s/24 scope global ow-veth-1-ns\n' "${FAKE_ADMIN_VETH_IP:-10.77.1.2}"
  exit 0
fi
if [[ "${1:-}" == "netns" && "${2:-}" == "add" ]]; then
  if [[ -n "${FAKE_ROUTE_BAD_ON_NETNS_ADD:-}" ]]; then
    : >"${FAKE_ROUTE_BAD_ON_NETNS_ADD}"
  fi
  exit 0
fi
if [[ "${1:-}" == "netns" && "${2:-}" == "exec" ]]; then
  shift 3
  if [[ "${1:-}" == "wg" ]]; then
    exec "$@"
  fi
  # Only the ping loops of lab_shared_key really run, against the fake ping.
  if [[ "${1:-}" == "bash" && "${4:-}" == "lab-ping" ]]; then
    echo "$$" >>"${FAKE_PING_PIDS:?}"
    exec "$@"
  fi
  exit 0
fi
if [[ "${FAKE_ROUTE_ADD_EXISTS:-0}" == "1" && "$*" == *"route add 10.200.200.0/24 dev wg"* ]]; then
  exit 2
fi
if [[ "${FAKE_IP_DEL_FAIL:-0}" == "1" ]]; then
  if [[ "${1:-}" == "netns" && "${2:-}" == "del" ]]; then
    exit 1
  fi
  if [[ "${1:-}" == "link" && "${2:-}" == "del" ]]; then
    exit 1
  fi
fi
exit 0
FAKE
chmod +x "$temporary/bin/ip"

cat >"$temporary/bin/wg" <<'FAKE'
#!/usr/bin/env bash
printf 'wg %s\n' "$*" >>"${FAKE_WG_LOG:?}"
if [[ "$*" == "show wg listen-port" ]]; then
  echo 40001
  exit 0
fi
if [[ "$*" == "show wg endpoints" ]]; then
  printf 'FAKESERVERPUBLICKEY=\t10.77.1.1:51820\n'
  exit 0
fi
if [[ "${1:-}" == "show" ]]; then
  echo 51820
  exit 0
fi
if [[ "${1:-}" == "setconf" ]]; then
  if [[ -n "${FAKE_WG_CONF_LOG:-}" && "${3:-}" == "/dev/stdin" ]]; then
    cat >"$FAKE_WG_CONF_LOG"
  elif [[ -n "${FAKE_WG_CONF_LOG:-}" && -n "${3:-}" && -f "$3" ]]; then
    cp "$3" "$FAKE_WG_CONF_LOG"
  fi
  exit 0
fi
exit 0
FAKE
chmod +x "$temporary/bin/wg"

cat >"$temporary/bin/ping" <<'FAKE'
#!/usr/bin/env bash
echo "ping $*" >>"${FAKE_EVENTS_LOG:?}"
FAKE
chmod +x "$temporary/bin/ping"

cat >"$temporary/bin/wg-quick" <<'FAKE'
#!/usr/bin/env bash
printf 'wg-quick %s\n' "$*" >>"${FAKE_WG_QUICK_LOG:?}"
if [[ "${1:-}" != "strip" ]]; then
  exit 2
fi
printf '%s\n' \
  '[Interface]' \
  'PrivateKey = FAKEPRIVATEKEYMUSTNOTLEAK' \
  '' \
  '[Peer]' \
  'PublicKey = FAKEPEERKEY' \
  'Endpoint = 203.0.113.1:51820' \
  'AllowedIPs = 10.200.200.0/24' \
  'PersistentKeepalive = 25'
FAKE
chmod +x "$temporary/bin/wg-quick"

validate_run() {
  local file="$1" scenario="$2" label="$3" expected_settle="${4:-}"
  python3 - "$file" "$scenario" "$label" "$expected_settle" <<'PY'
import json
import sys

path, scenario, label, expected_settle = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4]
with open(path, encoding="utf-8") as handle:
    data = json.load(handle)
assert data["scenario"] == scenario, data.get("scenario")
assert data["label"] == label, data.get("label")
for key in ("start", "end", "scenario_start", "scenario_end", "collect_until", "git_sha", "run_id"):
    assert isinstance(data.get(key), str) and data[key], key
assert data["start"] == data["scenario_start"]
assert data["end"] == data["scenario_end"]
assert isinstance(data["settle_seconds"], int)
assert data["settle_seconds"] >= 0
if expected_settle:
    assert data["settle_seconds"] == int(expected_settle), data["settle_seconds"]
assert data["collect_until_unix"] >= data["end_unix"]
journal = data["journal"]
assert journal["unit"] == "wardbell", journal
assert journal["lines"] == ["wardbell line one", "wardbell line two"], journal["lines"]
assert journal["entries"] == [
    {"ts": "2023-11-14T22:13:20Z", "message": "wardbell line one"},
    {"ts": "2023-11-14T22:13:21Z", "message": "wardbell line two"},
], journal["entries"]
assert journal["since"] < data["scenario_start"], (journal["since"], data["scenario_start"])
assert journal["until"] == data["collect_until"]
prom = data["prometheus"]
assert prom["step"] == "15s", prom["step"]
assert prom["start"] == data["start_unix"] - 120, (prom["start"], data["start_unix"])
assert prom["end"] == data["collect_until_unix"], (prom["end"], data["collect_until_unix"])
queries = prom["queries"]
for name in ("up", "openward_service_up", "peer_rx_rate", "peer_tx_rate", "endpoint_changes"):
    entry = queries[name]
    assert entry["query"], name
    assert entry["response"]["status"] == "success", name
assert queries["up"]["query"] == "up"
assert queries["openward_service_up"]["query"] == "openward_service_up"
assert "openward_peer_receive_bytes_total" in queries["peer_rx_rate"]["query"]
assert "openward_peer_transmit_bytes_total" in queries["peer_tx_rate"]["query"]
assert "openward_peer_endpoint_changes_total" in queries["endpoint_changes"]["query"]
print("valid")
PY
}

# Dry run by default: no stop/start, no sudo, no run file.
reset_logs
if ! "$root/scripts/fault-injection/service_down.sh" --label real >"$temporary/dry-run.out" 2>&1; then
  cat "$temporary/dry-run.out" >&2
  fail "service_down dry run failed"
fi
if grep -qE 'systemctl (stop|start) nginx' "$FAKE_SYSTEMCTL_LOG"; then
  fail "dry run touched nginx"
fi
if [[ -e "$HOME/wardbell-runs" ]]; then
  fail "dry run wrote a run directory"
fi
grep -q 'DRY RUN' "$temporary/dry-run.out" || fail "dry run printed no plan"
pass "service_down dry run has no side effect"

# Manual dry run prints numbered instructions without waiting or writing.
reset_logs
if ! "$root/scripts/fault-injection/manual_traffic.sh" >"$temporary/manual.out" 2>&1 </dev/null; then
  fail "manual_traffic dry run failed"
fi
grep -q '^Instructions:' "$temporary/manual.out" || fail "manual instructions missing"
grep -q '^1\.' "$temporary/manual.out" || fail "manual instructions are not numbered"
if [[ -e "$HOME/wardbell-runs" ]]; then
  fail "manual dry run wrote a run directory"
fi
pass "manual_traffic dry run prints instructions"

# Refuses to run when wardbell is inactive.
reset_logs
if FAKE_INACTIVE=wardbell "$root/scripts/fault-injection/idle_control.sh" >"$temporary/inactive.out" 2>&1; then
  fail "inactive wardbell was accepted"
fi
grep -q 'wardbell is not active' "$temporary/inactive.out" || fail "inactive reason missing"
pass "inactive wardbell is refused"

# Non-yes confirmation must not stop nginx.
reset_logs
if printf 'no\n' | "$root/scripts/fault-injection/service_down.sh" --apply --duration 1 >"$temporary/no-confirm.out" 2>&1; then
  fail "confirmation 'no' was accepted"
fi
if grep -q 'systemctl stop nginx' "$FAKE_SYSTEMCTL_LOG"; then
  fail "nginx was stopped without yes confirmation"
fi
pass "service_down requires yes confirmation"

# Interrupted apply must still restart nginx through the trap.
reset_logs
FAKE_SLEEP_REAL=1 "$root/scripts/fault-injection/service_down.sh" --apply --label real --duration 30 \
  >"$temporary/interrupted.out" 2>&1 <<<"yes" &
interrupted_pid=$!
stop_seen=0
for _ in $(seq 1 100); do
  if grep -q 'systemctl stop nginx' "$FAKE_SYSTEMCTL_LOG" 2>/dev/null; then
    stop_seen=1
    break
  fi
  sleep 0.1
done
if (( stop_seen == 0 )); then
  kill -TERM "$interrupted_pid" 2>/dev/null || true
  wait "$interrupted_pid" 2>/dev/null || true
  fail "service_down did not stop nginx in time"
fi
kill -TERM "$interrupted_pid" 2>/dev/null || true
set +e
wait "$interrupted_pid"
interrupted_status=$?
set -e
if [[ "$interrupted_status" == "0" ]]; then
  fail "interrupted service_down exited successfully"
fi
if ! grep -q 'systemctl start nginx' "$FAKE_SYSTEMCTL_LOG"; then
  cat "$temporary/interrupted.out" >&2
  fail "interrupted service_down did not restart nginx"
fi
if [[ -e "$HOME/wardbell-runs" ]]; then
  fail "interrupted service_down wrote a run file"
fi
pass "interrupted service_down restarts nginx"

# Idle control --apply records a valid JSON run with no service action.
reset_logs
if ! "$root/scripts/fault-injection/idle_control.sh" --apply --label benign --duration 1 \
  >"$temporary/idle.out" 2>&1; then
  cat "$temporary/idle.out" >&2
  fail "idle_control apply failed"
fi
if grep -qE 'systemctl (stop|start) nginx' "$FAKE_SYSTEMCTL_LOG"; then
  fail "idle_control touched nginx"
fi
idle_files=("$HOME"/wardbell-runs/*-idle_control.json)
if [[ ! -e "${idle_files[0]}" ]]; then
  fail "idle_control wrote no run file"
fi
if [[ "$(validate_run "${idle_files[0]}" idle_control benign 0)" != "valid" ]]; then
  fail "idle_control run file is invalid"
fi
pass "idle_control run file is valid JSON"

# Normal service_down --apply stops and starts nginx and records a valid trace.
reset_logs
if ! printf 'yes\n' | "$root/scripts/fault-injection/service_down.sh" --apply --label real --duration 1 \
  >"$temporary/service-down.out" 2>&1; then
  cat "$temporary/service-down.out" >&2
  fail "service_down apply failed"
fi
if ! grep -q 'systemctl stop nginx' "$FAKE_SYSTEMCTL_LOG" || ! grep -q 'systemctl start nginx' "$FAKE_SYSTEMCTL_LOG"; then
  fail "service_down did not stop and start nginx"
fi
service_files=("$HOME"/wardbell-runs/*-service_down.json)
if [[ ! -e "${service_files[0]}" ]]; then
  fail "service_down wrote no run file"
fi
if [[ "$(validate_run "${service_files[0]}" service_down real 600)" != "valid" ]]; then
  fail "service_down run file is invalid"
fi
grep -q 'journalctl -u wardbell --since ' "$FAKE_JOURNALCTL_LOG" || fail "journalctl was not called with -u wardbell --since"
grep -q -- '--until ' "$FAKE_JOURNALCTL_LOG" || fail "journalctl was not called with --until"
grep -q -- '-o json' "$FAKE_JOURNALCTL_LOG" || fail "journalctl was not called with -o json"
grep -q 'api/v1/query_range' "$FAKE_CURL_LOG" || fail "query_range was not called"
grep -q 'step=15s' "$FAKE_CURL_LOG" || fail "query_range step is not 15s"
grep -q 'query=up' "$FAKE_CURL_LOG" || fail "up query missing"
grep -q 'openward_service_up' "$FAKE_CURL_LOG" || fail "openward_service_up query missing"
grep -q 'openward_peer_receive_bytes_total' "$FAKE_CURL_LOG" || fail "rx rate query missing"
grep -q 'openward_peer_transmit_bytes_total' "$FAKE_CURL_LOG" || fail "tx rate query missing"
grep -q 'openward_peer_endpoint_changes_total' "$FAKE_CURL_LOG" || fail "endpoint changes query missing"
pass "service_down run file is valid JSON"


# --settle waits and prints the remaining time every 60 s (sleep is stubbed).
reset_logs
mkdir -p "$temporary/home-settle"
if ! HOME="$temporary/home-settle" "$root/scripts/fault-injection/idle_control.sh" \
  --apply --label benign --duration 1 --settle 120 >"$temporary/settle.out" 2>&1; then
  cat "$temporary/settle.out" >&2
  fail "settle scenario failed"
fi
grep -q 'settle remaining: 120s' "$temporary/settle.out" || fail "settle 120s line missing"
grep -q 'settle remaining: 60s' "$temporary/settle.out" || fail "settle 60s line missing"
grep -q '^sleep 60$' "$FAKE_SLEEP_LOG" || fail "settle did not sleep 60s"
settle_files=("$temporary/home-settle"/wardbell-runs/*-idle_control.json)
if [[ ! -e "${settle_files[0]}" ]]; then
  fail "settle run wrote no file"
fi
if [[ "$(validate_run "${settle_files[0]}" idle_control benign 120)" != "valid" ]]; then
  fail "settle run file is invalid"
fi
pass "settle waits and prints remaining time"

# Interrupting the settle wait still writes the run file.
reset_logs
mkdir -p "$temporary/home-settle-interrupt"
HOME="$temporary/home-settle-interrupt" FAKE_SLEEP_REAL=1 \
  "$root/scripts/fault-injection/idle_control.sh" --apply --label benign --duration 1 --settle 300 \
  >"$temporary/settle-interrupt.out" 2>&1 &
settle_pid=$!
settle_seen=0
for _ in $(seq 1 100); do
  if grep -q 'settle remaining:' "$temporary/settle-interrupt.out" 2>/dev/null; then
    settle_seen=1
    break
  fi
  sleep 0.1
done
if (( settle_seen == 0 )); then
  kill -TERM "$settle_pid" 2>/dev/null || true
  wait "$settle_pid" 2>/dev/null || true
  fail "settle wait did not start in time"
fi
kill -TERM "$settle_pid" 2>/dev/null || true
set +e
wait "$settle_pid"
settle_status=$?
set -e
if [[ "$settle_status" != "0" ]]; then
  cat "$temporary/settle-interrupt.out" >&2
  fail "interrupted settle exited with status $settle_status, want 0"
fi
grep -q 'settle interrupted; collecting now' "$temporary/settle-interrupt.out" || fail "settle interrupt message missing"
settle_interrupt_files=("$temporary/home-settle-interrupt"/wardbell-runs/*-idle_control.json)
if [[ ! -e "${settle_interrupt_files[0]}" ]]; then
  fail "interrupted settle wrote no run file"
fi
if [[ "$(validate_run "${settle_interrupt_files[0]}" idle_control benign 300)" != "valid" ]]; then
  fail "interrupted settle run file is invalid"
fi
pass "interrupted settle still writes the run file"

# A short manual window warns and N discards the run.
reset_logs
mkdir -p "$temporary/home-short"
if ! printf '\n\nn\n' | HOME="$temporary/home-short" \
  "$root/scripts/fault-injection/manual_traffic.sh" --apply --label benign --settle 0 \
  >"$temporary/short.out" 2>&1; then
  cat "$temporary/short.out" >&2
  fail "short manual run with N failed"
fi
grep -q 'no action was probably recorded' "$temporary/short.out" || fail "short-window warning missing"
grep -q 'keep this run? \[y/N\]' "$temporary/short.out" || fail "short-window prompt missing"
if [[ -e "$temporary/home-short/wardbell-runs" ]]; then
  fail "short manual run with N wrote a run file"
fi
pass "short manual window warns and N discards"

# A short manual window answered y keeps the run.
reset_logs
mkdir -p "$temporary/home-short-keep"
if ! printf '\n\ny\n' | HOME="$temporary/home-short-keep" \
  "$root/scripts/fault-injection/manual_endpoint_change.sh" --apply --label real --settle 0 \
  >"$temporary/short-keep.out" 2>&1; then
  cat "$temporary/short-keep.out" >&2
  fail "short manual run with y failed"
fi
grep -q 'no action was probably recorded' "$temporary/short-keep.out" || fail "short-window warning missing for keep"
short_files=("$temporary/home-short-keep"/wardbell-runs/*-manual_endpoint_change.json)
if [[ ! -e "${short_files[0]}" ]]; then
  fail "short manual run with y wrote no file"
fi
if [[ "$(validate_run "${short_files[0]}" manual_endpoint_change real 0)" != "valid" ]]; then
  fail "short manual kept run file is invalid"
fi
pass "short manual window answered y keeps the run"

# collect_only rebuilds a past event without touching services.
reset_logs
mkdir -p "$temporary/home-collect"
if ! HOME="$temporary/home-collect" "$root/scripts/fault-injection/collect_only.sh" \
  --scenario service_down --label real \
  --start 2026-12-16T10:00:00Z --end 2026-12-16T10:01:00Z --settle 120 \
  >"$temporary/collect-only.out" 2>&1; then
  cat "$temporary/collect-only.out" >&2
  fail "collect_only failed"
fi
collect_files=("$temporary/home-collect"/wardbell-runs/*-service_down.json)
if [[ ! -e "${collect_files[0]}" ]]; then
  fail "collect_only wrote no file"
fi
if [[ "$(validate_run "${collect_files[0]}" service_down real 120)" != "valid" ]]; then
  fail "collect_only run file is invalid"
fi
python3 - "${collect_files[0]}" <<'PY'
import json
import sys
with open(sys.argv[1], encoding="utf-8") as handle:
    data = json.load(handle)
assert data["start"] == "2026-12-16T10:00:00Z", data["start"]
assert data["scenario_start"] == "2026-12-16T10:00:00Z", data["scenario_start"]
assert data["end"] == "2026-12-16T10:01:00Z", data["end"]
assert data["scenario_end"] == "2026-12-16T10:01:00Z", data["scenario_end"]
assert data["collect_until"] == "2026-12-16T10:03:00Z", data["collect_until"]
assert data["journal"]["since"] == "2026-12-16T09:58:00Z", data["journal"]["since"]
assert data["journal"]["until"] == "2026-12-16T10:03:00Z", data["journal"]["until"]
PY
if grep -q 'systemctl\|sudo' "$FAKE_SYSTEMCTL_LOG" "$FAKE_SUDO_LOG"; then
  fail "collect_only touched systemctl or sudo"
fi
grep -q 'journalctl -u wardbell --since 2026-12-16T09:58:00Z --until 2026-12-16T10:03:00Z' "$FAKE_JOURNALCTL_LOG" || fail "collect_only journal window is wrong"
pass "collect_only rebuilds JSON read-only"

# An empty but readable journal window writes a trace and warns on stderr.
reset_logs
mkdir -p "$temporary/home-empty-journal"
if ! HOME="$temporary/home-empty-journal" FAKE_JOURNAL_EMPTY=1 \
  "$root/scripts/fault-injection/collect_only.sh" --scenario service_down --label real \
  --start 2026-12-16T10:00:00Z --end 2026-12-16T10:01:00Z --settle 0 \
  >"$temporary/empty-journal.out" 2>"$temporary/empty-journal.err"; then
  cat "$temporary/empty-journal.out" "$temporary/empty-journal.err" >&2
  fail "empty readable journal failed"
fi
grep -q 'journal window is empty' "$temporary/empty-journal.err" || fail "empty journal warning missing from stderr"
if grep -q 'journal window is empty' "$temporary/empty-journal.out"; then
  fail "empty journal warning was printed on stdout"
fi
empty_files=("$temporary/home-empty-journal"/wardbell-runs/*-service_down.json)
if [[ ! -e "${empty_files[0]}" ]]; then
  fail "empty readable journal wrote no trace"
fi
python3 - "${empty_files[0]}" <<'PY'
import json
import sys
with open(sys.argv[1], encoding="utf-8") as handle:
    data = json.load(handle)
assert data["journal"]["lines"] == [], data["journal"]["lines"]
assert data["journal"]["entries"] == [], data["journal"]["entries"]
print("valid")
PY
pass "empty journal window warns and still writes the trace"

# A denied journal (message with exit 0) must fail loudly and write nothing.
mkdir -p "$temporary/home-journal-denied"
if HOME="$temporary/home-journal-denied" FAKE_JOURNAL_ACCESS_DENIED=1 FAKE_JOURNAL_ACCESS_DENIED_EXIT=0 \
  "$root/scripts/fault-injection/collect_only.sh" --scenario service_down --label real \
  --start 2026-12-16T10:00:00Z --end 2026-12-16T10:01:00Z --settle 0 \
  >"$temporary/journal-denied.out" 2>"$temporary/journal-denied.err"; then
  fail "journal access denial with exit 0 was accepted"
fi
grep -qF "journal illisible : lance via sg systemd-journal -c '...' ou reconnecte-toi apres usermod -aG systemd-journal" \
  "$temporary/journal-denied.err" || fail "journal access denial message missing"
if [[ -e "$temporary/home-journal-denied/wardbell-runs" ]]; then
  fail "denied journal wrote a run directory"
fi
pass "denied journal message fails without a trace"

# A non-zero journalctl exit without an access message follows the same path.
mkdir -p "$temporary/home-journal-fail"
if HOME="$temporary/home-journal-fail" FAKE_JOURNAL_FAIL=1 \
  "$root/scripts/fault-injection/collect_only.sh" --scenario service_down --label real \
  --start 2026-12-16T10:00:00Z --end 2026-12-16T10:01:00Z --settle 0 \
  >"$temporary/journal-fail.out" 2>"$temporary/journal-fail.err"; then
  fail "non-zero journalctl exit was accepted"
fi
grep -qF "journal illisible : lance via sg systemd-journal -c '...' ou reconnecte-toi apres usermod -aG systemd-journal" \
  "$temporary/journal-fail.err" || fail "journalctl failure message missing"
if [[ -e "$temporary/home-journal-fail/wardbell-runs" ]]; then
  fail "failed journal wrote a run directory"
fi
pass "failed journalctl exits without a trace"

# --- Attack lab scripts (no root, no real network; ip, wg, wg-quick and curl are stubbed) ---

make_lab_config() {
  local dir="$1" name="$2" address="$3"
  mkdir -p "$dir"
  cat >"$dir/$name.conf" <<CONF
[Interface]
PrivateKey = AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=
Address = $address
DNS = 1.1.1.1

[Peer]
PublicKey = BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=
Endpoint = 203.0.113.1:51820
AllowedIPs = 10.200.200.0/24
PersistentKeepalive = 25
CONF
  chmod 600 "$dir/$name.conf"
}

assert_no_host_lab_commands() {
  local line
  while IFS= read -r line; do
    [[ "$line" == *"10.200.200."* ]] || continue
    case "$line" in
      "ip route get 10.200.200.2"*) ;;
      "ip -n "*) ;;
      "ip netns exec "*) ;;
      *) fail "host ip command touches 10.200.200.0/24: $line" ;;
    esac
  done <"$FAKE_IP_LOG"
  if grep -qE '(^| )(sysctl|iptables|nft)( |$)' "$FAKE_SUDO_LOG" "$FAKE_IP_LOG" "$FAKE_WG_LOG" 2>/dev/null; then
    fail "lab scripts called a forbidden host tool"
  fi
  if grep -q 'sudo wg setconf\|sudo ip route add\|sudo ip addr add 10\.200\.200' "$FAKE_SUDO_LOG" 2>/dev/null; then
    fail "lab scripts changed host WireGuard or host 10.200.200.0/24 state"
  fi
}

assert_probe_invocation() {
  local namespace="$1" duration="$2" own_ip="$3"
  shift 3
  local rules=("$@")
  python3 - "$FAKE_IP_LOG" "$root/backend/src/firewall/firewall.go" "$namespace" "$duration" "$own_ip" "${rules[@]}" <<'PY'
import re
import sys

log_path, firewall_path, namespace, duration, own_ip, *rules = sys.argv[1:]
with open(log_path, encoding="utf-8") as handle:
    all_lines = [line.rstrip("\n") for line in handle]
all_exec = [line for line in all_lines if line.startswith("ip netns exec ")]
if len(all_exec) != 1:
    print(f"expected exactly one ip netns exec invocation, got {len(all_exec)}: {all_exec}", file=sys.stderr)
    sys.exit(1)
line = all_exec[0]
if not line.startswith(f"ip netns exec {namespace} "):
    print(f"probe used the wrong namespace: {line}", file=sys.stderr)
    sys.exit(1)
marker = f" lab-probe {duration} "
if marker not in line:
    print(f"probe marker missing from: {line}", file=sys.stderr)
    sys.exit(1)
targets = line.split(marker, 1)[1].split()
for needle in ("ping -c 1 -W 1", "timeout 1 bash -c", "/dev/tcp/", "sleep 0.04"):
    if needle not in line:
        print(f"probe invocation is missing {needle!r}: {line}", file=sys.stderr)
        sys.exit(1)

rule_map = {}
with open(firewall_path, encoding="utf-8") as handle:
    for raw in handle:
        if 'ID: "' not in raw:
            continue
        rule_id = re.search(r'ID:\s*"([^"]+)"', raw)
        source = re.search(r'Source:\s*"([^"]+)"', raw)
        destination = re.search(r'Destination:\s*"([^"]+)"', raw)
        if rule_id and source and destination:
            rule_map[rule_id.group(1)] = (source.group(1), destination.group(1))

own_match = re.fullmatch(r"10\.200\.200\.([0-9]+)", own_ip)
if not own_match:
    print(f"unexpected own address {own_ip!r}", file=sys.stderr)
    sys.exit(1)
own_octet = int(own_match.group(1))
expected = set()
for rule in rules:
    if rule not in rule_map:
        print(f"rule {rule!r} not found in firewall.go", file=sys.stderr)
        sys.exit(1)
    source_range, destination = rule_map[rule]
    source_match = re.fullmatch(r"10\.200\.200\.([0-9]+)-10\.200\.200\.([0-9]+)", source_range)
    if not source_match:
        print(f"unexpected source range {source_range!r} for {rule}", file=sys.stderr)
        sys.exit(1)
    if not (int(source_match.group(1)) <= own_octet <= int(source_match.group(2))):
        print(f"own address {own_ip} is outside the {rule} source range {source_range}", file=sys.stderr)
        sys.exit(1)
    dest_match = re.fullmatch(r"10\.200\.200\.([0-9]+)-10\.200\.200\.([0-9]+)", destination)
    if dest_match:
        first, last = int(dest_match.group(1)), int(dest_match.group(2))
    elif destination == "10.200.200.0/24":
        first, last = 0, 255
    else:
        print(f"unsupported destination {destination!r} for {rule}", file=sys.stderr)
        sys.exit(1)
    for octet in range(first, last + 1):
        if octet in (0, 1, 255, own_octet):
            continue
        expected.add(f"10.200.200.{octet}")

actual = set(targets)
if len(targets) != len(actual):
    print("probe targets contain duplicates", file=sys.stderr)
    sys.exit(1)
if actual != expected:
    print(f"missing targets: {sorted(expected - actual)}", file=sys.stderr)
    print(f"extra targets: {sorted(actual - expected)}", file=sys.stderr)
    sys.exit(1)
for target in targets:
    target_match = re.fullmatch(r"10\.200\.200\.([0-9]+)", target)
    if not target_match or int(target_match.group(1)) in (0, 1, 255, own_octet):
        print(f"forbidden target in probe: {target}", file=sys.stderr)
        sys.exit(1)
print("valid")
PY
}

# netns up/down: namespace-local routes, veth lifecycle, no host 10.200.200.0/24 changes.
lab_netns_dir="$temporary/lab-netns"
make_lab_config "$lab_netns_dir" lab-admin 10.200.200.2/24
make_lab_config "$lab_netns_dir" lab-guest 10.200.200.200/24
make_lab_config "$lab_netns_dir" lab-gamer 10.200.200.150/24
make_lab_config "$lab_netns_dir" lab-employee 10.200.200.100/24
make_lab_config "$lab_netns_dir" lab-server 10.200.200.50/24
reset_logs
if ! OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" "$root/scripts/fault-injection/lab/netns.sh" up lab-admin lab-guest \
  >"$temporary/netns-up.out" 2>&1; then
  cat "$temporary/netns-up.out" >&2
  fail "lab netns up failed"
fi
grep -q 'ip netns add ow-lab-admin' "$FAKE_IP_LOG" || fail "lab namespace was not created"
grep -q 'ip link add ow-veth-1 type veth peer name ow-veth-1-ns' "$FAKE_IP_LOG" || fail "lab veth was not created"
grep -q 'ip addr add 10.77.1.1/24 dev ow-veth-1' "$FAKE_IP_LOG" || fail "host veth address missing"
grep -q 'ip -n ow-lab-admin addr add 10.77.1.2/24 dev ow-veth-1-ns' "$FAKE_IP_LOG" || fail "namespace veth address missing"
grep -q 'ip -n ow-lab-admin route add 10.200.200.0/24 dev wg' "$FAKE_IP_LOG" || fail "namespace route missing"
grep -q 'ip netns add ow-lab-guest' "$FAKE_IP_LOG" || fail "lab-guest namespace was not created"
grep -q 'ip addr add 10.77.2.1/24 dev ow-veth-2' "$FAKE_IP_LOG" || fail "lab-guest host veth address missing"
grep -q 'ip -n ow-lab-guest route add 10.200.200.0/24 dev wg' "$FAKE_IP_LOG" || fail "lab-guest route missing"
grep -q 'ip -n ow-lab-admin addr add 10.200.200.2/24 dev wg' "$FAKE_IP_LOG" || fail "lab-admin peer address missing"
grep -q 'ip -n ow-lab-guest addr add 10.200.200.200/24 dev wg' "$FAKE_IP_LOG" || fail "lab-guest peer address missing"
grep -q 'wg show wg0 listen-port' "$FAKE_WG_LOG" || fail "listen port was not read with wg show"
if [[ -s "$FAKE_WG_QUICK_LOG" ]]; then
  fail "wg-quick was called; AppArmor confines it on Ubuntu 25.10 and later"
fi
grep -q 'setconf wg /dev/stdin' "$FAKE_WG_LOG" || fail "wg setconf did not read the config from a pipe"
if [[ "$(grep -c 'setconf wg' "$FAKE_WG_LOG")" -lt 2 ]]; then
  fail "wg setconf was not called for both peers"
fi
if [[ ! -f "$FAKE_WG_CONF_LOG" ]]; then
  fail "wg setconf received no config"
fi
grep -q '^Endpoint = 10.77.2.1:51820$' "$FAKE_WG_CONF_LOG" || fail "peer Endpoint was not replaced by the lab gateway"
grep -q '^PersistentKeepalive = 25$' "$FAKE_WG_CONF_LOG" || fail "PersistentKeepalive 25 missing"
grep -q '^PrivateKey = ' "$FAKE_WG_CONF_LOG" || fail "stripped config lost the PrivateKey"
if grep -qiE '^(Address|DNS|MTU|Table|PreUp|PostUp|PreDown|PostDown|SaveConfig)[[:space:]]*=' "$FAKE_WG_CONF_LOG"; then
  fail "stripped config still holds wg-quick only keys"
fi
if grep -q 'AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=' "$temporary/netns-up.out" "$FAKE_WG_LOG" "$FAKE_IP_LOG" "$FAKE_SUDO_LOG" 2>/dev/null; then
  fail "private key was displayed or logged"
fi
if [[ ! -f "$lab_netns_dir/up-lab-admin" || ! -f "$lab_netns_dir/up-lab-guest" ]]; then
  fail "up state timestamp was not recorded for both peers"
fi
if [[ "$(stat -c '%a' "$lab_netns_dir/up-lab-admin")" != "600" ]]; then
  fail "up state file is not mode 600"
fi
assert_no_host_lab_commands
if (( $(grep -c '^ip route get 10.200.200.2' "$FAKE_IP_LOG") < 2 )); then
  fail "lab netns up did not check the host route before and after"
fi
pass "lab netns up isolates the 10.200.200.0/24 route and keeps host state unchanged"

reset_logs
if ! OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" "$root/scripts/fault-injection/lab/netns.sh" down lab-admin lab-guest \
  >"$temporary/netns-down.out" 2>&1; then
  cat "$temporary/netns-down.out" >&2
  fail "lab netns down failed"
fi
grep -q 'ip netns del ow-lab-admin' "$FAKE_IP_LOG" || fail "lab namespace was not removed"
grep -q 'ip link del ow-veth-1' "$FAKE_IP_LOG" || fail "lab veth was not removed"
grep -q 'ip addr del 10.77.1.1/24 dev ow-veth-1' "$FAKE_IP_LOG" || fail "host veth address was not removed"
grep -q 'ip netns del ow-lab-guest' "$FAKE_IP_LOG" || fail "lab-guest namespace was not removed"
if [[ -e "$lab_netns_dir/up-lab-admin" || -e "$lab_netns_dir/up-lab-guest" ]]; then
  fail "down did not remove the up state timestamps"
fi
assert_no_host_lab_commands
if (( $(grep -c '^ip route get 10.200.200.2' "$FAKE_IP_LOG") < 2 )); then
  fail "lab netns down did not check the host route before and after"
fi
reset_logs
if ! OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" FAKE_IP_DEL_FAIL=1 "$root/scripts/fault-injection/lab/netns.sh" down lab-admin lab-guest \
  >"$temporary/netns-down-again.out" 2>&1; then
  cat "$temporary/netns-down-again.out" >&2
  fail "second lab netns down was not idempotent"
fi
pass "lab netns down is idempotent"

# Off-hostname refusal happens before any ip command.
reset_logs
if OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" FAKE_HOSTNAME=some-other-host \
  "$root/scripts/fault-injection/lab/netns.sh" up lab-admin >"$temporary/netns-host.out" 2>&1; then
  fail "netns accepted a foreign hostname"
fi
grep -q 'vps-ded0d41e' "$temporary/netns-host.out" || fail "hostname refusal reason missing"
if [[ -s "$FAKE_IP_LOG" ]]; then
  fail "netns touched ip before refusing a foreign hostname"
fi
pass "lab netns refuses a foreign hostname without side effects"

# Route check failure after up rolls back the namespace and veth.
route_bad_marker="$temporary/route-bad"
rm -f "$route_bad_marker"
reset_logs
if OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" FAKE_ROUTE_BAD_ON_NETNS_ADD="$route_bad_marker" \
  "$root/scripts/fault-injection/lab/netns.sh" up lab-admin >"$temporary/netns-rollback.out" 2>&1; then
  fail "netns up accepted a host route that left the lab interface"
fi
grep -q 'ip netns del ow-lab-admin' "$FAKE_IP_LOG" || fail "route failure did not remove the namespace"
grep -q 'ip link del ow-veth-1' "$FAKE_IP_LOG" || fail "route failure did not remove the veth"
if [[ -e "$lab_netns_dir/up-lab-admin" ]]; then
  fail "route failure left an up state timestamp"
fi
rm -f "$route_bad_marker"
assert_no_host_lab_commands
pass "lab netns rolls back when the host route check fails"

# A /24 peer address creates a connected route; the lab route replace fallback must work.
reset_logs
if ! OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" FAKE_ROUTE_ADD_EXISTS=1   "$root/scripts/fault-injection/lab/netns.sh" up lab-admin >"$temporary/netns-route-exists.out" 2>&1; then
  cat "$temporary/netns-route-exists.out" >&2
  fail "lab netns up failed when the connected peer route already existed"
fi
grep -q 'ip -n ow-lab-admin route replace 10.200.200.0/24 dev wg' "$FAKE_IP_LOG" || fail "namespace route replace fallback missing"
reset_logs
if ! OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" "$root/scripts/fault-injection/lab/netns.sh" down lab-admin   >"$temporary/netns-route-exists-down.out" 2>&1; then
  cat "$temporary/netns-route-exists-down.out" >&2
  fail "cleanup after route replace test failed"
fi
pass "lab netns accepts an existing connected /24 peer route"

# Lot B peer indexes 3/4/5 keep the same host safety and namespace-local routes.
reset_logs
if ! OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" "$root/scripts/fault-injection/lab/netns.sh" up lab-gamer lab-employee lab-server \
  >"$temporary/netns-lotb-up.out" 2>&1; then
  cat "$temporary/netns-lotb-up.out" >&2
  fail "lab netns up failed for gamer, employee and server"
fi
grep -q 'ip netns add ow-lab-gamer' "$FAKE_IP_LOG" || fail "lab-gamer namespace was not created"
grep -q 'ip link add ow-veth-3 type veth peer name ow-veth-3-ns' "$FAKE_IP_LOG" || fail "lab-gamer veth index 3 missing"
grep -q 'ip addr add 10.77.3.1/24 dev ow-veth-3' "$FAKE_IP_LOG" || fail "lab-gamer host veth address missing"
grep -q 'ip -n ow-lab-gamer addr add 10.77.3.2/24 dev ow-veth-3-ns' "$FAKE_IP_LOG" || fail "lab-gamer namespace veth address missing"
grep -q 'ip -n ow-lab-gamer addr add 10.200.200.150/24 dev wg' "$FAKE_IP_LOG" || fail "lab-gamer peer address missing"
grep -q 'ip -n ow-lab-gamer route add 10.200.200.0/24 dev wg' "$FAKE_IP_LOG" || fail "lab-gamer namespace route missing"
grep -q 'ip netns add ow-lab-employee' "$FAKE_IP_LOG" || fail "lab-employee namespace was not created"
grep -q 'ip link add ow-veth-4 type veth peer name ow-veth-4-ns' "$FAKE_IP_LOG" || fail "lab-employee veth index 4 missing"
grep -q 'ip addr add 10.77.4.1/24 dev ow-veth-4' "$FAKE_IP_LOG" || fail "lab-employee host veth address missing"
grep -q 'ip -n ow-lab-employee addr add 10.200.200.100/24 dev wg' "$FAKE_IP_LOG" || fail "lab-employee peer address missing"
grep -q 'ip netns add ow-lab-server' "$FAKE_IP_LOG" || fail "lab-server namespace was not created"
grep -q 'ip link add ow-veth-5 type veth peer name ow-veth-5-ns' "$FAKE_IP_LOG" || fail "lab-server veth index 5 missing"
grep -q 'ip addr add 10.77.5.1/24 dev ow-veth-5' "$FAKE_IP_LOG" || fail "lab-server host veth address missing"
grep -q 'ip -n ow-lab-server addr add 10.200.200.50/24 dev wg' "$FAKE_IP_LOG" || fail "lab-server peer address missing"
if [[ ! -f "$lab_netns_dir/up-lab-gamer" || ! -f "$lab_netns_dir/up-lab-employee" || ! -f "$lab_netns_dir/up-lab-server" ]]; then
  fail "up state timestamps missing for Lot B peers"
fi
if (( $(grep -c '^ip route get 10.200.200.2' "$FAKE_IP_LOG") < 6 )); then
  fail "Lot B peers did not check the host route before and after"
fi
grep -q '^Endpoint = 10.77.5.1:51820$' "$FAKE_WG_CONF_LOG" || fail "lab-server endpoint was not replaced by its lab gateway"
assert_no_host_lab_commands
reset_logs
if ! OPENWARD_LAB_CONFIG_DIR="$lab_netns_dir" "$root/scripts/fault-injection/lab/netns.sh" down lab-gamer lab-employee lab-server \
  >"$temporary/netns-lotb-down.out" 2>&1; then
  cat "$temporary/netns-lotb-down.out" >&2
  fail "lab netns down failed for gamer, employee and server"
fi
if [[ -e "$lab_netns_dir/up-lab-gamer" || -e "$lab_netns_dir/up-lab-employee" || -e "$lab_netns_dir/up-lab-server" ]]; then
  fail "Lot B peers left up state timestamps"
fi
pass "lab netns supports gamer, employee and server indexes"

# Lab scenarios dry-run by default without writing windows or traces.
mkdir -p "$temporary/home-lab-dry"
for scenario_script in lab_admin_roam.sh lab_admin_travel.sh lab_shared_key.sh lab_guest_scan.sh lab_gamer_lateral.sh lab_employee_lateral.sh lab_server_mirror.sh lab_peers_idle.sh; do
  reset_logs
  if ! HOME="$temporary/home-lab-dry" "$root/scripts/fault-injection/lab/$scenario_script" --settle 0 \
    >"$temporary/lab-dry-${scenario_script}.out" 2>&1; then
    cat "$temporary/lab-dry-${scenario_script}.out" >&2
    fail "lab dry run failed for $scenario_script"
  fi
  grep -q 'DRY RUN' "$temporary/lab-dry-${scenario_script}.out" || fail "lab dry run printed no plan for $scenario_script"
  if [[ -s "$FAKE_IP_LOG" || -s "$FAKE_WG_LOG" || -s "$FAKE_SUDO_LOG" ]]; then
    fail "lab dry run called ip, wg or sudo for $scenario_script"
  fi
done
if [[ -e "$temporary/home-lab-dry/wardbell-runs" ]]; then
  fail "lab dry run wrote run files or windows"
fi
pass "lab scenarios dry-run without side effects"

reset_logs
if ! HOME="$temporary/home-lab-dry" "$root/scripts/fault-injection/lab/lab_peers_idle.sh" --settle 0 --peers lab-gamer,lab-server \
  >"$temporary/lab-dry-peers.out" 2>&1; then
  cat "$temporary/lab-dry-peers.out" >&2
  fail "lab_peers_idle --peers dry run failed"
fi
grep -q 'lab-gamer,lab-server' "$temporary/lab-dry-peers.out" || fail "lab_peers_idle dry run did not show selected peers"
if [[ -s "$FAKE_IP_LOG" ]]; then
  fail "lab_peers_idle dry run touched ip"
fi

# lab_admin_roam refuses when lab-admin has been up for less than 20 minutes.
lab_short_dir="$temporary/lab-short"
mkdir -p "$lab_short_dir"
printf '%s\n' "$(( $(date -u +%s) - 60 ))" >"$lab_short_dir/up-lab-admin"
chmod 600 "$lab_short_dir/up-lab-admin"
mkdir -p "$temporary/home-lab-short"
reset_logs
if HOME="$temporary/home-lab-short" OPENWARD_LAB_CONFIG_DIR="$lab_short_dir" \
  "$root/scripts/fault-injection/lab/lab_admin_roam.sh" --apply --duration 2 --settle 0 \
  >"$temporary/lab-short.out" 2>&1; then
  fail "lab_admin_roam accepted a peer up for less than 20 minutes"
fi
grep -q 'la premiere connexion est elle-meme une nouvelle IP' "$temporary/lab-short.out" || fail "short-up refusal message missing"
if [[ -e "$temporary/home-lab-short/wardbell-runs" ]]; then
  fail "refused lab_admin_roam wrote a window"
fi
pass "lab_admin_roam refuses when the first connection could be the new IP"

# lab_admin_roam changes to an unused address, records it, logs the window and verifies the metric.
lab_roam_dir="$temporary/lab-roam"
mkdir -p "$lab_roam_dir"
printf '%s\n' "$(( $(date -u +%s) - 1800 ))" >"$lab_roam_dir/up-lab-admin"
chmod 600 "$lab_roam_dir/up-lab-admin"
for octet in $(seq 2 253); do
  printf '10.77.1.%s\n' "$octet"
done >"$lab_roam_dir/used-lab-admin"
chmod 600 "$lab_roam_dir/used-lab-admin"
mkdir -p "$temporary/home-lab-roam"
reset_logs
if ! printf 'yes\n' | HOME="$temporary/home-lab-roam" OPENWARD_LAB_CONFIG_DIR="$lab_roam_dir" \
  FAKE_ADMIN_VETH_IP=10.77.1.2 "$root/scripts/fault-injection/lab/lab_admin_roam.sh" \
  --apply --duration 2 --settle 0 >"$temporary/lab-roam.out" 2>&1; then
  cat "$temporary/lab-roam.out" >&2
  fail "lab_admin_roam apply failed"
fi
grep -q 'ip -n ow-lab-admin addr del 10.77.1.2/24 dev ow-veth-1-ns' "$FAKE_IP_LOG" || fail "old lab-admin source address was not removed"
grep -q 'ip -n ow-lab-admin addr add 10.77.1.254/24 dev ow-veth-1-ns' "$FAKE_IP_LOG" || fail "new unused lab-admin source address was not used"
grep -qx '10.77.1.254' "$lab_roam_dir/used-lab-admin" || fail "chosen address was not recorded in used-lab-admin"
if [[ "$(stat -c '%a' "$lab_roam_dir/used-lab-admin")" != "600" ]]; then
  fail "used-lab-admin is not mode 600"
fi
if [[ -n "$(sort "$lab_roam_dir/used-lab-admin" | uniq -d)" ]]; then
  fail "used-lab-admin contains a reused address"
fi
windows_file="$temporary/home-lab-roam/wardbell-runs/lab-windows.tsv"
if [[ ! -f "$windows_file" ]]; then
  fail "lab-windows.tsv was not written"
fi
IFS=$'\t' read -r window_scenario window_label window_start window_end < <(tail -n 1 "$windows_file")
if [[ "$window_scenario" != "lab_admin_roam" || "$window_label" != "benign" ]]; then
  fail "lab window row is wrong: $window_scenario $window_label"
fi
if [[ ! "$window_start" =~ Z$ || ! "$window_end" =~ Z$ ]]; then
  fail "lab window timestamps are not ISO UTC"
fi
grep -q '/api/v1/query' "$FAKE_CURL_LOG" || fail "Prometheus instant verification query was not called"
grep -q 'openward_peer_endpoint_new_ip_total' "$FAKE_CURL_LOG" || fail "roam verification query is wrong"
grep -q 'peer="lab-admin"' "$FAKE_CURL_LOG" || fail "roam verification peer is wrong"
roam_files=("$temporary/home-lab-roam"/wardbell-runs/*-lab_admin_roam.json)
if [[ ! -e "${roam_files[0]}" ]]; then
  fail "lab_admin_roam wrote no trace via collect_only"
fi
if [[ "$(validate_run "${roam_files[0]}" lab_admin_roam benign 0)" != "valid" ]]; then
  fail "lab_admin_roam run file is invalid"
fi
if grep -oE 'addr add [0-9.]+' "$FAKE_IP_LOG" | grep -vq 'addr add 10\.77\.1\.'; then
  fail "lab_admin_roam left 10.77.1.0/24"
fi
if grep -q '^wg set' "$FAKE_WG_LOG"; then
  fail "lab_admin_roam changed the WireGuard port or endpoint"
fi
assert_no_host_lab_commands
pass "lab_admin_roam uses a fresh address and verifies the endpoint metric"

# Exhausted used-lab-admin file is refused without overwriting the window log.
reset_logs
if printf 'yes\n' | HOME="$temporary/home-lab-roam" OPENWARD_LAB_CONFIG_DIR="$lab_roam_dir" \
  "$root/scripts/fault-injection/lab/lab_admin_roam.sh" --apply --duration 2 --settle 0 \
  >"$temporary/lab-roam-full.out" 2>&1; then
  fail "lab_admin_roam accepted an exhausted used file"
fi
grep -q 'epuise' "$temporary/lab-roam-full.out" || fail "exhausted address error missing"
if [[ "$(wc -l < "$windows_file" | tr -d ' ')" != "1" ]]; then
  fail "refused exhausted run added a window"
fi
pass "lab_admin_roam refuses an exhausted address pool"

# Verification failure is explicit and still leaves the window in lab-windows.tsv.
lab_verify_dir="$temporary/lab-verify-fail"
mkdir -p "$lab_verify_dir" "$temporary/home-lab-verify-fail"
printf '%s\n' "$(( $(date -u +%s) - 1800 ))" >"$lab_verify_dir/up-lab-admin"
chmod 600 "$lab_verify_dir/up-lab-admin"
reset_logs
if printf 'yes\n' | HOME="$temporary/home-lab-verify-fail" OPENWARD_LAB_CONFIG_DIR="$lab_verify_dir" \
  FAKE_LAB_VERIFY_VALUE=0 "$root/scripts/fault-injection/lab/lab_admin_roam.sh" \
  --apply --duration 2 --settle 0 >"$temporary/lab-verify-fail.out" 2>&1; then
  fail "lab_admin_roam accepted an unmoved signal"
fi
grep -q 'expected signal did not move' "$temporary/lab-verify-fail.out" || fail "unmoved signal error missing"
if [[ ! -f "$temporary/home-lab-verify-fail/wardbell-runs/lab-windows.tsv" ]]; then
  fail "verification failure did not log the window"
fi
if compgen -G "$temporary/home-lab-verify-fail/wardbell-runs/*-lab_admin_roam.json" >/dev/null; then
  fail "verification failure wrote a trace"
fi
pass "lab verification failures are explicit"

# lab_guest_scan only probes guest_to_all DROP targets in 10.200.200.0/24, never the host .1 or its own IP.
mkdir -p "$temporary/home-lab-scan"
reset_logs
if ! printf 'yes\n' | HOME="$temporary/home-lab-scan" FAKE_SLEEP_FAST=1 FAKE_GUEST_IP=10.200.200.200 \
  "$root/scripts/fault-injection/lab/lab_guest_scan.sh" --apply --duration 1 --settle 0 \
  >"$temporary/lab-scan.out" 2>&1; then
  cat "$temporary/lab-scan.out" >&2
  fail "lab_guest_scan apply failed"
fi
if ! assert_probe_invocation ow-lab-guest 1 10.200.200.200 guest_to_all; then
  fail "guest scan probe invocation or targets are wrong"
fi
grep -q 'openward_firewall_drops_total' "$FAKE_CURL_LOG" || fail "guest scan verification query is wrong"
grep -q 'rule="guest_to_all"' "$FAKE_CURL_LOG" || fail "guest scan verification rule is wrong"
scan_files=("$temporary/home-lab-scan"/wardbell-runs/*-lab_guest_scan.json)
if [[ ! -e "${scan_files[0]}" ]]; then
  fail "lab_guest_scan wrote no trace via collect_only"
fi
if [[ "$(validate_run "${scan_files[0]}" lab_guest_scan real 0)" != "valid" ]]; then
  fail "lab_guest_scan run file is invalid"
fi
grep -q $'lab_guest_scan\treal\t' "$temporary/home-lab-scan/wardbell-runs/lab-windows.tsv" || fail "lab_guest_scan window row missing"
assert_no_host_lab_commands
pass "lab_guest_scan probes only in-subnet guest DROP targets"

# lab_peers_idle is a benign silent window and requires both namespaces.
mkdir -p "$temporary/home-lab-idle"
reset_logs
if ! printf 'yes\n' | HOME="$temporary/home-lab-idle" FAKE_SLEEP_FAST=1 \
  "$root/scripts/fault-injection/lab/lab_peers_idle.sh" --apply --duration 1 --settle 0 \
  >"$temporary/lab-idle.out" 2>&1; then
  cat "$temporary/lab-idle.out" >&2
  fail "lab_peers_idle apply failed"
fi
idle_files=("$temporary/home-lab-idle"/wardbell-runs/*-lab_peers_idle.json)
if [[ ! -e "${idle_files[0]}" ]]; then
  fail "lab_peers_idle wrote no trace via collect_only"
fi
if [[ "$(validate_run "${idle_files[0]}" lab_peers_idle benign 0)" != "valid" ]]; then
  fail "lab_peers_idle run file is invalid"
fi
grep -q $'lab_peers_idle\tbenign\t' "$temporary/home-lab-idle/wardbell-runs/lab-windows.tsv" || fail "lab_peers_idle window row missing"
pass "lab_peers_idle records a benign silent window"

# Lot B scans: one namespace invocation, firewall-derived targets and both rule metrics.
for spec in \
  "lab_gamer_lateral.sh:ow-lab-gamer:10.200.200.150:gamer_to_internal,gamer_to_guest" \
  "lab_employee_lateral.sh:ow-lab-employee:10.200.200.100:employee_to_servers,employee_to_humans" \
  "lab_server_mirror.sh:ow-lab-server:10.200.200.50:server_to_admin,server_to_humans"; do
  IFS=':' read -r scenario_script namespace own_ip rule_csv <<< "$spec"
  scenario="${scenario_script%.sh}"
  scenario_home="$temporary/home-$scenario"
  mkdir -p "$scenario_home"
  IFS=',' read -ra rules <<< "$rule_csv"
  reset_logs
  if ! printf 'yes\n' | HOME="$scenario_home" "$root/scripts/fault-injection/lab/$scenario_script" \
    --apply --duration 1 --settle 0 >"$temporary/$scenario.out" 2>&1; then
    cat "$temporary/$scenario.out" >&2
    fail "$scenario apply failed"
  fi
  if ! assert_probe_invocation "$namespace" 1 "$own_ip" "${rules[@]}"; then
    fail "$scenario probe invocation or targets are wrong"
  fi
  for rule in "${rules[@]}"; do
    grep -q "rule=\"$rule\"" "$FAKE_CURL_LOG" || fail "$scenario verification missing rule $rule"
  done
  scenario_files=("$scenario_home"/wardbell-runs/*-"$scenario".json)
  if [[ ! -e "${scenario_files[0]}" ]]; then
    fail "$scenario wrote no trace via collect_only"
  fi
  if [[ "$(validate_run "${scenario_files[0]}" "$scenario" real 0)" != "valid" ]]; then
    fail "$scenario run file is invalid"
  fi
  grep -q "$scenario"$'\treal\t' "$scenario_home/wardbell-runs/lab-windows.tsv" || fail "$scenario window row missing"
  assert_no_host_lab_commands
  pass "$scenario uses one namespace invocation and only its DROP ranges"
done

# lab_peers_idle --peers selects and checks the requested namespaces.
mkdir -p "$temporary/home-lab-idle-peers"
reset_logs
if ! printf 'yes\n' | HOME="$temporary/home-lab-idle-peers" FAKE_SLEEP_FAST=1 \
  "$root/scripts/fault-injection/lab/lab_peers_idle.sh" --peers lab-gamer,lab-server --apply \
  --duration 1 --settle 0 >"$temporary/lab-idle-peers.out" 2>&1; then
  cat "$temporary/lab-idle-peers.out" >&2
  fail "lab_peers_idle --peers apply failed"
fi
grep -q '^ip netns exec ow-lab-gamer true$' "$FAKE_IP_LOG" || fail "lab_peers_idle did not check lab-gamer"
grep -q '^ip netns exec ow-lab-server true$' "$FAKE_IP_LOG" || fail "lab_peers_idle did not check lab-server"
if grep -qE '^ip netns exec ow-lab-(admin|guest) true$' "$FAKE_IP_LOG"; then
  fail "lab_peers_idle --peers checked unselected peers"
fi
idle_peer_files=("$temporary/home-lab-idle-peers"/wardbell-runs/*-lab_peers_idle.json)
if [[ ! -e "${idle_peer_files[0]}" ]]; then
  fail "lab_peers_idle --peers wrote no trace"
fi
if [[ "$(validate_run "${idle_peer_files[0]}" lab_peers_idle benign 0)" != "valid" ]]; then
  fail "lab_peers_idle --peers run file is invalid"
fi
reset_logs
if "$root/scripts/fault-injection/lab/lab_peers_idle.sh" --peers lab-bogus --settle 0 \
  >"$temporary/lab-idle-bad-peer.out" 2>&1; then
  fail "lab_peers_idle accepted an unknown peer with --peers"
fi
grep -q 'unknown lab peer' "$temporary/lab-idle-bad-peer.out" || fail "unknown peer error missing"
pass "lab_peers_idle accepts --peers and rejects unknown peers"

# Lab apply refuses a foreign hostname before asking for confirmation.
reset_logs
if FAKE_HOSTNAME=some-other-host "$root/scripts/fault-injection/lab/lab_peers_idle.sh" \
  --apply --duration 1 --settle 0 >"$temporary/lab-host.out" 2>&1; then
  fail "lab scenario accepted a foreign hostname"
fi
grep -q 'vps-ded0d41e' "$temporary/lab-host.out" || fail "lab hostname refusal reason missing"
for scenario_script in lab_gamer_lateral.sh lab_employee_lateral.sh lab_server_mirror.sh; do
  reset_logs
  if FAKE_HOSTNAME=some-other-host "$root/scripts/fault-injection/lab/$scenario_script" \
    --apply --duration 1 --settle 0 >"$temporary/lab-host-$scenario_script.out" 2>&1; then
    fail "$scenario_script accepted a foreign hostname"
  fi
  grep -q 'vps-ded0d41e' "$temporary/lab-host-$scenario_script.out" || fail "$scenario_script hostname refusal reason missing"
done
pass "lab scenarios refuse a foreign hostname"

# --- Lot C: identity scenarios ---

lab_private_key='AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA='

# new_lab_c prepares one config directory with lab-admin up for 30 minutes and
# one home and temporary directory, and clears the logs.
new_lab_c() {
  lotc_dir="$temporary/lotc-$1"
  lotc_home="$temporary/home-lotc-$1"
  lotc_tmp="$temporary/tmp-lotc-$1"
  lotc_out="$temporary/lotc-$1.out"
  mkdir -p "$lotc_home" "$lotc_tmp"
  make_lab_config "$lotc_dir" lab-admin 10.200.200.2/24
  printf '%s\n' "$(( $(date -u +%s) - 1800 ))" >"$lotc_dir/up-lab-admin"
  chmod 600 "$lotc_dir/up-lab-admin"
  export FAKE_PING_PIDS="$temporary/lotc-$1.pids"
  : >"$FAKE_PING_PIDS"
  reset_logs
}

run_lab_c() {
  local script="$1"
  shift
  HOME="$lotc_home" TMPDIR="$lotc_tmp" OPENWARD_LAB_CONFIG_DIR="$lotc_dir" FAKE_SLEEP_REAL=1 \
    "$root/scripts/fault-injection/lab/$script" --apply "$@" >"$lotc_out" 2>&1 <<<"yes"
}

# start_lab_c runs the scenario in the background and returns when the pattern
# is in the events log or the output.
start_lab_c() {
  local pattern="$1"
  shift
  HOME="$lotc_home" TMPDIR="$lotc_tmp" OPENWARD_LAB_CONFIG_DIR="$lotc_dir" FAKE_SLEEP_REAL=1 \
    "$root/scripts/fault-injection/lab/$1" --apply "${@:2}" >"$lotc_out" 2>&1 <<<"yes" &
  lotc_pid=$!
  for _ in $(seq 1 100); do
    if grep -q -- "$pattern" "$FAKE_EVENTS_LOG" "$lotc_out" 2>/dev/null; then
      return 0
    fi
    sleep 0.1
  done
  kill -TERM "$lotc_pid" 2>/dev/null || true
  cat "$lotc_out" >&2
  fail "$1 never reached: $pattern"
}

wait_lab_c() {
  lotc_status=0
  wait "$lotc_pid" || lotc_status=$?
}

assert_lab_c_common() {
  assert_no_host_lab_commands
  if grep -qF "$lab_private_key" "$lotc_out" "$FAKE_IP_LOG" "$FAKE_WG_LOG" "$FAKE_SUDO_LOG" "$FAKE_CURL_LOG" "$FAKE_EVENTS_LOG" ||
    grep -rqF "$lab_private_key" "$lotc_home" "$lotc_tmp"; then
    fail "private key was displayed, logged or written"
  fi
  if grep -qE 'private-key|dump|showconf' "$FAKE_WG_LOG" || [[ -s "$FAKE_WG_QUICK_LOG" ]]; then
    fail "a lab scenario read a private key or used wg-quick"
  fi
  if grep -qE '^wg (set|setconf|syncconf|addconf) wg0' "$FAKE_WG_LOG" || grep -qE '^sudo wg set' "$FAKE_SUDO_LOG"; then
    fail "a lab scenario changed the host WireGuard interface"
  fi
  if [[ -n "$(ls -A "$lotc_tmp")" ]]; then
    fail "a lab scenario left temporary files"
  fi
}

# replay_travel replays the ip and wg calls and prints the lab-admin state when
# the collection starts ("collect") and at the end ("final").
replay_travel() {
  python3 - "$FAKE_EVENTS_LOG" <<'PY'
import re
import sys

ns = ["10.77.1.2/24"]
host = ["10.77.1.1/24"]
port, endpoint = "40001", "10.77.1.1:51820"

def show(name):
    print(name, ",".join(ns), ",".join(host), port, endpoint)

collected = False
for line in open(sys.argv[1], encoding="utf-8"):
    line = line.strip()
    if line == "collect":
        if not collected:
            show("collect")
        collected = True
        continue
    match = re.fullmatch(r"ip (-n ow-lab-admin )?addr (add|del) (\S+) dev (ow-veth-1(?:-ns)?)", line)
    if match:
        target = ns if match.group(1) else host
        assert match.group(4) == ("ow-veth-1-ns" if match.group(1) else "ow-veth-1"), line
        if match.group(2) == "add" and match.group(3) not in target:
            target.append(match.group(3))
        elif match.group(2) == "del" and match.group(3) in target:
            target.remove(match.group(3))
        continue
    match = re.fullmatch(r"ip netns exec ow-lab-admin wg set wg listen-port (\d+) peer FAKESERVERPUBLICKEY= endpoint (\S+)", line)
    if match:
        port, endpoint = match.groups()
        continue
    assert " wg set " not in line, "unexpected wg set: " + line
show("final")
PY
}
travel_initial='10.77.1.2/24 10.77.1.1/24 40001 10.77.1.1:51820'

assert_travel_restored() {
  local state
  state="$(replay_travel)" || fail "cannot replay the lab_admin_travel calls"
  if [[ "$(tail -n 1 <<<"$state")" != "final $travel_initial" ]]; then
    fail "lab_admin_travel did not restore lab-admin ($1): $state"
  fi
}

assert_clone_removed() {
  local pid
  if [[ -n "$(ls -A "$FAKE_CLONE_STATE")" ]]; then
    fail "the clone namespace or veth is still present ($1)"
  fi
  while IFS= read -r pid; do
    if kill -0 "$pid" 2>/dev/null; then
      fail "a ping loop is still running ($1)"
    fi
  done <"$FAKE_PING_PIDS"
}

# lab-admin itself may only be read, checked and pinged from.
assert_admin_untouched() {
  if grep 'ow-lab-admin\|ow-veth-1' "$FAKE_IP_LOG" |
    grep -vE '^ip netns exec ow-lab-admin (true$|wg show wg listen-port$|bash -c .* lab-ping )' | grep -q .; then
    fail "lab_shared_key changed lab-admin"
  fi
}

# Wrong label, foreign hostname and a recent lab-admin are refused.
for spec in lab_admin_roam:real lab_admin_travel:real lab_shared_key:benign; do
  scenario="${spec%%:*}"
  new_lab_c "refuse-$scenario"
  if run_lab_c "$scenario.sh" --label "${spec#*:}" --duration 2 --settle 0; then
    fail "$scenario accepted a wrong label"
  fi
  grep -q 'must use label' "$lotc_out" || fail "$scenario label refusal reason missing"
  if FAKE_HOSTNAME=some-other-host run_lab_c "$scenario.sh" --duration 2 --settle 0; then
    fail "$scenario accepted a foreign hostname"
  fi
  grep -q 'vps-ded0d41e' "$lotc_out" || fail "$scenario hostname refusal reason missing"
  if [[ -s "$FAKE_IP_LOG" ]]; then
    fail "$scenario touched ip before refusing"
  fi
  printf '%s\n' "$(( $(date -u +%s) - 1100 ))" >"$lotc_dir/up-lab-admin"
  if run_lab_c "$scenario.sh" --duration 2 --settle 0; then
    fail "$scenario accepted lab-admin up for less than 20 minutes"
  fi
  grep -q 'at least 20 minutes' "$lotc_out" || fail "$scenario short-up refusal reason missing"
  printf '%s\n' "$(( $(date -u +%s) - 1800 ))" >"$lotc_dir/up-lab-admin"
  if FAKE_ROUTE_BAD=1 run_lab_c "$scenario.sh" --duration 2 --settle 0; then
    fail "$scenario accepted a wrong host route"
  fi
  grep -q 'host route to 10.200.200.2' "$lotc_out" || fail "$scenario host route refusal reason missing"
  if grep -qE 'addr (add|del)|netns add|link add' "$FAKE_IP_LOG" || grep -q '^wg set' "$FAKE_WG_LOG"; then
    fail "refused $scenario changed the lab"
  fi
  if [[ -e "$lotc_home/wardbell-runs" || -e "$lotc_dir/used-networks" ]]; then
    fail "refused $scenario wrote a window or a network"
  fi
done
pass "lot C scenarios refuse a wrong label, hostname, uptime or host route"

# Travel: new /16, new port and endpoint, restored only after the collection.
new_lab_c travel
if ! run_lab_c lab_admin_travel.sh --duration 2 --settle 0; then
  cat "$lotc_out" >&2
  fail "lab_admin_travel apply failed"
fi
travel_state="$(replay_travel)" || fail "cannot replay the lab_admin_travel calls"
read -r _ travel_ns travel_host travel_port travel_endpoint < <(head -n 1 <<<"$travel_state")
if [[ "$travel_ns $travel_host $travel_endpoint" != "10.78.1.2/24 10.77.1.1/24,10.78.1.1/24 10.78.1.1:51820" ]]; then
  fail "lab_admin_travel state at collection is wrong: $travel_state"
fi
if [[ "$travel_port" == "40001" || "$travel_port" == "51820" ]]; then
  fail "lab_admin_travel did not choose a new port"
fi
assert_travel_restored success
if [[ "$(cat "$lotc_dir/used-networks")" != "10.78.0.0/16" || "$(stat -c '%a' "$lotc_dir/used-networks")" != "600" ]]; then
  fail "used-networks content or mode is wrong"
fi
grep -q 'increase(openward_peer_endpoint_new_ip_total{peer="lab-admin"}' "$FAKE_CURL_LOG" || fail "travel verification query is wrong"
travel_files=("$lotc_home"/wardbell-runs/*-lab_admin_travel.json)
if [[ "$(validate_run "${travel_files[0]}" lab_admin_travel benign 0)" != "valid" ]]; then
  fail "lab_admin_travel run file is invalid"
fi
grep -q $'lab_admin_travel\tbenign\t' "$lotc_home/wardbell-runs/lab-windows.tsv" || fail "lab_admin_travel window row missing"
if (( $(grep -c '^ip route get 10.200.200.2' "$FAKE_IP_LOG") < 3 )); then
  fail "lab_admin_travel did not check the host route before, during and after"
fi
assert_lab_c_common
pass "lab_admin_travel moves to a new /16 and restores after the collection"

new_lab_c travel-verify
if FAKE_LAB_VERIFY_VALUE=0 run_lab_c lab_admin_travel.sh --duration 2 --settle 0; then
  fail "lab_admin_travel accepted an unmoved signal"
fi
assert_travel_restored "failed verification"
assert_lab_c_common
new_lab_c travel-half
if FAKE_IP_FAIL_ON="addr add 10.78.1.2/24" run_lab_c lab_admin_travel.sh --duration 2 --settle 0; then
  fail "lab_admin_travel accepted a failed address change"
fi
assert_travel_restored "half-applied move"
assert_lab_c_common
new_lab_c travel-term
start_lab_c 'wg set wg listen-port' lab_admin_travel.sh --duration 8 --settle 0
kill -TERM "$lotc_pid"
wait_lab_c
[[ "$lotc_status" == "143" ]] || fail "interrupted lab_admin_travel exited with $lotc_status, want 143"
assert_travel_restored SIGTERM
assert_lab_c_common
pass "lab_admin_travel restores lab-admin on failure and on SIGTERM"

# Interrupting the settle still collects, and the way back comes after it.
new_lab_c travel-settle
start_lab_c 'settle remaining' lab_admin_travel.sh --duration 2 --settle 300
kill -TERM "$lotc_pid"
wait_lab_c
[[ "$lotc_status" == "0" ]] || fail "settle interrupt made lab_admin_travel exit with $lotc_status"
compgen -G "$lotc_home/wardbell-runs/*-lab_admin_travel.json" >/dev/null || fail "settle interrupt lost the travel trace"
replay_travel | grep -q '^collect 10.78.1.2/24 ' || fail "lab_admin_travel restored before the collection"
assert_travel_restored "settle interrupt"
pass "lab_admin_travel still collects when the settle is interrupted"

# Shared key: a second namespace with the same config, then a full removal.
new_lab_c shared
if ! run_lab_c lab_shared_key.sh --duration 2 --settle 0; then
  cat "$lotc_out" >&2
  fail "lab_shared_key apply failed"
fi
for expected in \
  'ip netns add ow-lab-clone' \
  'ip addr add 10.78.1.1/24 dev ow-vclone' \
  'ip -n ow-lab-clone addr add 10.78.1.2/24 dev ow-vclone-ns' \
  'ip -n ow-lab-clone addr add 10.200.200.2/24 dev wg'; do
  grep -qxF "$expected" "$FAKE_IP_LOG" || fail "lab_shared_key did not run: $expected"
done
if grep -oE 'ow-v[a-z0-9-]+' "$FAKE_IP_LOG" | awk 'length($0) > 15 { found = 1 } END { exit !found }'; then
  fail "a lab interface name is longer than 15 characters"
fi
grep -q '^Endpoint = 10.78.1.1:51820$' "$FAKE_WG_CONF_LOG" || fail "the clone endpoint is wrong"
grep -qF "PrivateKey = $lab_private_key" "$FAKE_WG_CONF_LOG" || fail "the clone does not use the lab-admin key"
clone_port="$(sed -n 's/^wg set wg listen-port \([0-9]*\)$/\1/p' "$FAKE_WG_LOG")"
if [[ ! "$clone_port" =~ ^[0-9]+$ || "$clone_port" == "40001" || "$clone_port" == "51820" ]]; then
  fail "the clone has no port of its own: '$clone_port'"
fi
grep -q '^ip netns exec ow-lab-admin bash -c .* lab-ping ' "$FAKE_IP_LOG" || fail "lab-admin did not ping"
grep -q '^ip netns exec ow-lab-clone bash -c .* lab-ping ' "$FAKE_IP_LOG" || fail "the clone did not ping"
ping_count="$(grep -c '^ping -c 1 -W 1 10.200.200.1$' "$FAKE_EVENTS_LOG")"
if (( ping_count < 4 || ping_count > 8 )); then
  fail "expected about one ping per second per namespace, got $ping_count in 2s"
fi
for metric in new_ip flaps; do
  grep -q "increase(openward_peer_endpoint_${metric}_total{peer=\"lab-admin\"}" "$FAKE_CURL_LOG" || fail "shared key verification misses $metric"
done
grep -qx 'measured flap increase=1' "$lotc_out" || fail "the measured flap increase was not printed"
assert_clone_removed success
if [[ "$(grep -nxF 'ip netns del ow-lab-clone' "$FAKE_EVENTS_LOG" | cut -d: -f1)" -gt "$(grep -nx collect "$FAKE_EVENTS_LOG" | head -n 1 | cut -d: -f1)" ]]; then
  fail "the clone was removed after the collection"
fi
shared_files=("$lotc_home"/wardbell-runs/*-lab_shared_key.json)
if [[ "$(validate_run "${shared_files[0]}" lab_shared_key real 0)" != "valid" ]]; then
  fail "lab_shared_key run file is invalid"
fi
grep -q $'lab_shared_key\treal\t' "$lotc_home/wardbell-runs/lab-windows.tsv" || fail "lab_shared_key window row missing"
if (( $(grep -c '^ip route get 10.200.200.2' "$FAKE_IP_LOG") < 3 )); then
  fail "lab_shared_key did not check the host route before, during and after"
fi
assert_admin_untouched
assert_lab_c_common
pass "lab_shared_key runs a clone next to an unchanged lab-admin and removes it"

# No measured flap, a failed flap query and an invalid value all keep the trace.
for spec in \
  "zero:FAKE_LAB_FLAPS_VALUE=0:WARN: measured flap increase=0, trace kept" \
  "error:FAKE_LAB_FLAPS_FAIL=1:WARN: flap increase could not be measured, trace kept" \
  "invalid:FAKE_LAB_FLAPS_VALUE=NaN:WARN: flap increase could not be measured, trace kept"; do
  IFS=':' read -r case_name setting warning <<<"$spec"
  new_lab_c "shared-flaps-$case_name"
  export "${setting?}"
  if ! run_lab_c lab_shared_key.sh --duration 1 --settle 0; then
    cat "$lotc_out" >&2
    fail "lab_shared_key failed on flap case $case_name"
  fi
  unset "${setting%%=*}"
  grep -qxF "$warning" "$lotc_out" || fail "flap warning missing for case $case_name"
  shared_files=("$lotc_home"/wardbell-runs/*-lab_shared_key.json)
  if [[ "$(validate_run "${shared_files[0]}" lab_shared_key real 0)" != "valid" ]]; then
    fail "lab_shared_key lost the trace on flap case $case_name"
  fi
  assert_clone_removed "flap case $case_name"
  assert_admin_untouched
  assert_lab_c_common
done
pass "lab_shared_key keeps the trace when no flap is measured"

new_lab_c shared-verify
if FAKE_LAB_VERIFY_VALUE=0 FAKE_LAB_FLAPS_VALUE=1 run_lab_c lab_shared_key.sh --duration 1 --settle 0; then
  fail "lab_shared_key accepted a run without a new IP"
fi
grep -q 'expected signal did not move: openward_peer_endpoint_new_ip_total' "$lotc_out" || fail "missing new IP error is wrong"
if compgen -G "$lotc_home/wardbell-runs/*-lab_shared_key.json" >/dev/null; then
  fail "lab_shared_key kept a trace without a new IP"
fi
assert_clone_removed "failed verification"
assert_lab_c_common
new_lab_c shared-half
if FAKE_IP_FAIL_ON="ow-lab-clone link add wg type wireguard" run_lab_c lab_shared_key.sh --duration 1 --settle 0; then
  fail "lab_shared_key accepted a failed clone setup"
fi
assert_clone_removed "failed setup"
assert_admin_untouched
assert_lab_c_common
new_lab_c shared-term
start_lab_c '^ping ' lab_shared_key.sh --duration 60 --settle 0
for _ in $(seq 1 50); do
  (( $(wc -l <"$FAKE_PING_PIDS") >= 2 )) && break
  sleep 0.1
done
(( $(wc -l <"$FAKE_PING_PIDS") == 2 )) || fail "lab_shared_key did not start both ping loops"
kill -TERM "$lotc_pid"
wait_lab_c
[[ "$lotc_status" == "143" ]] || fail "interrupted lab_shared_key exited with $lotc_status, want 143"
assert_clone_removed SIGTERM
assert_admin_untouched
assert_lab_c_common
pass "lab_shared_key removes the clone and both ping loops on failure and on SIGTERM"

new_lab_c shared-stale
: >"$FAKE_CLONE_STATE/namespace"
if run_lab_c lab_shared_key.sh --duration 1 --settle 0; then
  fail "lab_shared_key accepted a clone from an earlier run"
fi
grep -q 'earlier run is still present' "$lotc_out" || fail "stale clone refusal reason missing"
if grep -q 'netns add\|netns del' "$FAKE_IP_LOG"; then
  fail "lab_shared_key touched a clone it did not create"
fi
pass "lab_shared_key refuses a leftover clone"

# Allocator: no reuse, no overlap with the host, explicit exhaustion.
lab_allocate() {
  OPENWARD_LAB_CONFIG_DIR="$lotc_dir" bash -c \
    'source "$1/scripts/fault-injection/common.sh"; source "$1/scripts/fault-injection/lab/common.sh"; lab_allocate_network' \
    allocate "$root" 2>"$lotc_out"
}
new_lab_c allocator
[[ "$(lab_allocate)" == "78" && "$(lab_allocate)" == "79" ]] || fail "the allocator reused a network"
host_routes=$'10.80.4.0/24 dev eth1\nunreachable 10.81.0.0/16\n10.82.0.0/15 via 192.0.2.1 dev eth0\n'
got="$(FAKE_HOST_ROUTES="$host_routes" FAKE_HOST_ADDRESS=10.84.9.5/32 lab_allocate)" || fail "the allocator failed next to host routes"
[[ "$got" == "85" ]] || fail "the allocator chose 10.$got.0.0/16, which overlaps the host"
if FAKE_HOST_ROUTES=$'10.0.0.0/8 dev eth1\n' lab_allocate; then
  fail "the allocator ignored a covering host route"
fi
[[ "$(wc -l <"$lotc_dir/used-networks")" == "3" ]] || fail "a refused allocation was recorded"
for octet in $(seq 78 127); do
  printf '10.%s.0.0/16\n' "$octet"
done >"$lotc_dir/used-networks"
if lab_allocate; then
  fail "the allocator accepted an exhausted pool"
fi
grep -q 'epuise' "$lotc_out" || fail "network exhaustion error missing"
if run_lab_c lab_admin_travel.sh --duration 2 --settle 0; then
  fail "lab_admin_travel accepted an exhausted pool"
fi
if grep -qE 'addr (add|del)' "$FAKE_IP_LOG"; then
  fail "lab_admin_travel changed an address without a network"
fi
printf 'garbage\n' >"$lotc_dir/used-networks"
if lab_allocate; then
  fail "the allocator ignored an unreadable record"
fi
pass "the lab network allocator never reuses or overlaps a network"

echo "fault injection tests passed"
