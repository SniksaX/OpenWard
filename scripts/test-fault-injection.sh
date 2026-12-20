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
  printf '{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"%s"]}]}}\n' "${FAKE_LAB_VERIFY_VALUE:-1}" >"$out"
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
  exit 0
fi
if [[ "$*" == *"-n ow-lab-guest -o -4 addr show dev wg"* ]]; then
  printf '6: wg    inet %s/24 scope global wg\n' "${FAKE_GUEST_IP:-10.200.200.200}"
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

# netns up/down: namespace-local routes, veth lifecycle, no host 10.200.200.0/24 changes.
lab_netns_dir="$temporary/lab-netns"
make_lab_config "$lab_netns_dir" lab-admin 10.200.200.2/24
make_lab_config "$lab_netns_dir" lab-guest 10.200.200.200/24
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

# Lab scenarios dry-run by default without writing windows or traces.
mkdir -p "$temporary/home-lab-dry"
for scenario_script in lab_stolen_key.sh lab_guest_scan.sh lab_peers_idle.sh; do
  reset_logs
  if ! HOME="$temporary/home-lab-dry" "$root/scripts/fault-injection/lab/$scenario_script" --settle 0 \
    >"$temporary/lab-dry-${scenario_script}.out" 2>&1; then
    cat "$temporary/lab-dry-${scenario_script}.out" >&2
    fail "lab dry run failed for $scenario_script"
  fi
  grep -q 'DRY RUN' "$temporary/lab-dry-${scenario_script}.out" || fail "lab dry run printed no plan for $scenario_script"
done
if [[ -e "$temporary/home-lab-dry/wardbell-runs" ]]; then
  fail "lab dry run wrote run files or windows"
fi
pass "lab scenarios dry-run without side effects"

# lab_stolen_key refuses when lab-admin has been up for less than 20 minutes.
lab_short_dir="$temporary/lab-short"
mkdir -p "$lab_short_dir"
printf '%s\n' "$(( $(date -u +%s) - 60 ))" >"$lab_short_dir/up-lab-admin"
chmod 600 "$lab_short_dir/up-lab-admin"
mkdir -p "$temporary/home-lab-short"
reset_logs
if HOME="$temporary/home-lab-short" OPENWARD_LAB_CONFIG_DIR="$lab_short_dir" \
  "$root/scripts/fault-injection/lab/lab_stolen_key.sh" --apply --duration 2 --settle 0 \
  >"$temporary/lab-short.out" 2>&1; then
  fail "lab_stolen_key accepted a peer up for less than 20 minutes"
fi
grep -q 'la premiere connexion est elle-meme une nouvelle IP' "$temporary/lab-short.out" || fail "short-up refusal message missing"
if [[ -e "$temporary/home-lab-short/wardbell-runs" ]]; then
  fail "refused lab_stolen_key wrote a window"
fi
pass "lab_stolen_key refuses when the first connection could be the new IP"

# lab_stolen_key changes to an unused address, records it, logs the window and verifies the metric.
lab_stolen_dir="$temporary/lab-stolen"
mkdir -p "$lab_stolen_dir"
printf '%s\n' "$(( $(date -u +%s) - 1800 ))" >"$lab_stolen_dir/up-lab-admin"
chmod 600 "$lab_stolen_dir/up-lab-admin"
for octet in $(seq 2 253); do
  printf '10.77.1.%s\n' "$octet"
done >"$lab_stolen_dir/used-lab-admin"
chmod 600 "$lab_stolen_dir/used-lab-admin"
mkdir -p "$temporary/home-lab-stolen"
reset_logs
if ! printf 'yes\n' | HOME="$temporary/home-lab-stolen" OPENWARD_LAB_CONFIG_DIR="$lab_stolen_dir" \
  FAKE_ADMIN_VETH_IP=10.77.1.2 "$root/scripts/fault-injection/lab/lab_stolen_key.sh" \
  --apply --duration 2 --settle 0 >"$temporary/lab-stolen.out" 2>&1; then
  cat "$temporary/lab-stolen.out" >&2
  fail "lab_stolen_key apply failed"
fi
grep -q 'ip -n ow-lab-admin addr del 10.77.1.2/24 dev ow-veth-1-ns' "$FAKE_IP_LOG" || fail "old lab-admin source address was not removed"
grep -q 'ip -n ow-lab-admin addr add 10.77.1.254/24 dev ow-veth-1-ns' "$FAKE_IP_LOG" || fail "new unused lab-admin source address was not used"
grep -qx '10.77.1.254' "$lab_stolen_dir/used-lab-admin" || fail "chosen address was not recorded in used-lab-admin"
if [[ "$(stat -c '%a' "$lab_stolen_dir/used-lab-admin")" != "600" ]]; then
  fail "used-lab-admin is not mode 600"
fi
if [[ -n "$(sort "$lab_stolen_dir/used-lab-admin" | uniq -d)" ]]; then
  fail "used-lab-admin contains a reused address"
fi
windows_file="$temporary/home-lab-stolen/wardbell-runs/lab-windows.tsv"
if [[ ! -f "$windows_file" ]]; then
  fail "lab-windows.tsv was not written"
fi
IFS=$'\t' read -r window_scenario window_label window_start window_end < <(tail -n 1 "$windows_file")
if [[ "$window_scenario" != "lab_stolen_key" || "$window_label" != "real" ]]; then
  fail "lab window row is wrong: $window_scenario $window_label"
fi
if [[ ! "$window_start" =~ Z$ || ! "$window_end" =~ Z$ ]]; then
  fail "lab window timestamps are not ISO UTC"
fi
grep -q '/api/v1/query' "$FAKE_CURL_LOG" || fail "Prometheus instant verification query was not called"
grep -q 'openward_peer_endpoint_new_ip_total' "$FAKE_CURL_LOG" || fail "stolen-key verification query is wrong"
grep -q 'peer="lab-admin"' "$FAKE_CURL_LOG" || fail "stolen-key verification peer is wrong"
stolen_files=("$temporary/home-lab-stolen"/wardbell-runs/*-lab_stolen_key.json)
if [[ ! -e "${stolen_files[0]}" ]]; then
  fail "lab_stolen_key wrote no trace via collect_only"
fi
if [[ "$(validate_run "${stolen_files[0]}" lab_stolen_key real 0)" != "valid" ]]; then
  fail "lab_stolen_key run file is invalid"
fi
assert_no_host_lab_commands
pass "lab_stolen_key uses a fresh address and verifies the endpoint metric"

# Exhausted used-lab-admin file is refused without overwriting the window log.
reset_logs
if printf 'yes\n' | HOME="$temporary/home-lab-stolen" OPENWARD_LAB_CONFIG_DIR="$lab_stolen_dir" \
  "$root/scripts/fault-injection/lab/lab_stolen_key.sh" --apply --duration 2 --settle 0 \
  >"$temporary/lab-stolen-full.out" 2>&1; then
  fail "lab_stolen_key accepted an exhausted used file"
fi
grep -q 'epuise' "$temporary/lab-stolen-full.out" || fail "exhausted address error missing"
if [[ "$(wc -l < "$windows_file" | tr -d ' ')" != "1" ]]; then
  fail "refused exhausted run added a window"
fi
pass "lab_stolen_key refuses an exhausted address pool"

# Verification failure is explicit and still leaves the window in lab-windows.tsv.
lab_verify_dir="$temporary/lab-verify-fail"
mkdir -p "$lab_verify_dir" "$temporary/home-lab-verify-fail"
printf '%s\n' "$(( $(date -u +%s) - 1800 ))" >"$lab_verify_dir/up-lab-admin"
chmod 600 "$lab_verify_dir/up-lab-admin"
reset_logs
if printf 'yes\n' | HOME="$temporary/home-lab-verify-fail" OPENWARD_LAB_CONFIG_DIR="$lab_verify_dir" \
  FAKE_LAB_VERIFY_VALUE=0 "$root/scripts/fault-injection/lab/lab_stolen_key.sh" \
  --apply --duration 2 --settle 0 >"$temporary/lab-verify-fail.out" 2>&1; then
  fail "lab_stolen_key accepted an unmoved signal"
fi
grep -q 'expected signal did not move' "$temporary/lab-verify-fail.out" || fail "unmoved signal error missing"
if [[ ! -f "$temporary/home-lab-verify-fail/wardbell-runs/lab-windows.tsv" ]]; then
  fail "verification failure did not log the window"
fi
if compgen -G "$temporary/home-lab-verify-fail/wardbell-runs/*-lab_stolen_key.json" >/dev/null; then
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
scan_expected="$temporary/scan-expected"
scan_actual="$temporary/scan-actual"
: >"$scan_expected"
for octet in $(seq 2 254); do
  [[ "$octet" == "200" ]] && continue
  printf '10.200.200.%s\n' "$octet" >>"$scan_expected"
done
sort -o "$scan_expected" "$scan_expected"
{
  grep -oE 'ip netns exec ow-lab-guest ping -c 1 -W 1 10\.200\.200\.[0-9]+' "$FAKE_IP_LOG" | awk '{print $NF}' || true
  grep -oE 'dev/tcp/10\.200\.200\.[0-9]+/80' "$FAKE_IP_LOG" | sed -E 's#dev/tcp/(10\.200\.200\.[0-9]+)/80#\1#' || true
} | sort -u >"$scan_actual"
if ! diff -u "$scan_expected" "$scan_actual" >"$temporary/scan.diff"; then
  cat "$temporary/scan.diff" >&2
  fail "guest scan targets differ from the firewalled range"
fi
if grep -q '10\.200\.200\.1$\|10\.200\.200\.200$' "$scan_actual"; then
  fail "guest scan probed the host or its own address"
fi
grep -q 'sleep 0\.04' "$FAKE_SLEEP_LOG" || fail "guest scan rate limit sleep missing"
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

# Lab apply refuses a foreign hostname before asking for confirmation.
reset_logs
if FAKE_HOSTNAME=some-other-host "$root/scripts/fault-injection/lab/lab_peers_idle.sh" \
  --apply --duration 1 --settle 0 >"$temporary/lab-host.out" 2>&1; then
  fail "lab scenario accepted a foreign hostname"
fi
grep -q 'vps-ded0d41e' "$temporary/lab-host.out" || fail "lab hostname refusal reason missing"
pass "lab scenarios refuse a foreign hostname"

echo "fault injection tests passed"
