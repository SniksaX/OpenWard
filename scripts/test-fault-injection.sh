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
: >"$FAKE_SYSTEMCTL_LOG"
: >"$FAKE_SUDO_LOG"
: >"$FAKE_CURL_LOG"
: >"$FAKE_JOURNALCTL_LOG"
: >"$FAKE_SLEEP_LOG"

reset_logs() {
  : >"$FAKE_SYSTEMCTL_LOG"
  : >"$FAKE_SUDO_LOG"
  : >"$FAKE_CURL_LOG"
  : >"$FAKE_JOURNALCTL_LOG"
  : >"$FAKE_SLEEP_LOG"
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
if [[ "$1" == *.* ]]; then
  exec /bin/sleep "$@"
fi
if [[ "${FAKE_SLEEP_REAL:-0}" == "1" ]]; then
  exec /bin/sleep "$@"
fi
exit 0
FAKE
chmod +x "$temporary/bin/sleep"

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

echo "fault injection tests passed"
