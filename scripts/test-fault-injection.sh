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
: >"$FAKE_SYSTEMCTL_LOG"
: >"$FAKE_SUDO_LOG"
: >"$FAKE_CURL_LOG"
: >"$FAKE_JOURNALCTL_LOG"

reset_logs() {
  : >"$FAKE_SYSTEMCTL_LOG"
  : >"$FAKE_SUDO_LOG"
  : >"$FAKE_CURL_LOG"
  : >"$FAKE_JOURNALCTL_LOG"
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
printf '%s\n' '{"status":"success","data":{"resultType":"matrix","result":[]}}' >"$out"
FAKE
chmod +x "$temporary/bin/curl"

cat >"$temporary/bin/journalctl" <<'FAKE'
#!/usr/bin/env bash
printf 'journalctl %s\n' "$*" >>"${FAKE_JOURNALCTL_LOG:?}"
printf 'wardbell line one\nwardbell line two\n'
FAKE
chmod +x "$temporary/bin/journalctl"

validate_run() {
  local file="$1" scenario="$2" label="$3"
  python3 - "$file" "$scenario" "$label" <<'PY'
import json
import sys

path, scenario, label = sys.argv[1], sys.argv[2], sys.argv[3]
with open(path, encoding="utf-8") as handle:
    data = json.load(handle)
assert data["scenario"] == scenario, data.get("scenario")
assert data["label"] == label, data.get("label")
for key in ("start", "end", "git_sha", "run_id"):
    assert isinstance(data.get(key), str) and data[key], key
journal = data["journal"]
assert journal["unit"] == "wardbell", journal
assert journal["lines"] == ["wardbell line one", "wardbell line two"], journal["lines"]
prom = data["prometheus"]
assert prom["step"] == "15s", prom["step"]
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
"$root/scripts/fault-injection/service_down.sh" --apply --label real --duration 30 \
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
if [[ "$(validate_run "${idle_files[0]}" idle_control benign)" != "valid" ]]; then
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
if [[ "$(validate_run "${service_files[0]}" service_down real)" != "valid" ]]; then
  fail "service_down run file is invalid"
fi
grep -q 'journalctl -u wardbell --since ' "$FAKE_JOURNALCTL_LOG" || fail "journalctl was not called with -u wardbell --since"
grep -q -- '--until ' "$FAKE_JOURNALCTL_LOG" || fail "journalctl was not called with --until"
grep -q 'api/v1/query_range' "$FAKE_CURL_LOG" || fail "query_range was not called"
grep -q 'step=15s' "$FAKE_CURL_LOG" || fail "query_range step is not 15s"
grep -q 'query=up' "$FAKE_CURL_LOG" || fail "up query missing"
grep -q 'openward_service_up' "$FAKE_CURL_LOG" || fail "openward_service_up query missing"
grep -q 'openward_peer_receive_bytes_total' "$FAKE_CURL_LOG" || fail "rx rate query missing"
grep -q 'openward_peer_transmit_bytes_total' "$FAKE_CURL_LOG" || fail "tx rate query missing"
grep -q 'openward_peer_endpoint_changes_total' "$FAKE_CURL_LOG" || fail "endpoint changes query missing"
pass "service_down run file is valid JSON"

echo "fault injection tests passed"
