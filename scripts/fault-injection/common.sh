#!/usr/bin/env bash
# Shared helpers for Wardbell fault-injection scenarios. Every scenario is a
# dry run unless --apply is given. The trap restores nginx if a run is
# interrupted after it was stopped. During the post-scenario settle wait an
# interrupt stops waiting and collects the trace instead.
set -euo pipefail

FAULT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$FAULT_DIR/../.." && pwd)"

APPLY=0
LABEL=""
DURATION=""
SETTLE=""
SCENARIO=""
DEFAULT_LABEL=""
DEFAULT_DURATION=""
MAX_DURATION=""
DEFAULT_SETTLE=""
SETTLE_SECONDS=0
SETTLING=0
SETTLE_INTERRUPTED=0
SETTLE_SLEEP_PID=""
RUN_ID=""
TMP_DIR=""
START_ISO=""
END_ISO=""
START_EPOCH=""
END_EPOCH=""
COLLECT_UNTIL_ISO=""
COLLECT_UNTIL_EPOCH=""
RESTORE_NEEDED=0

PREROLL_SECONDS=120
SHORT_MANUAL_WINDOW_SECONDS=20

PROMETHEUS_URL="${PROMETHEUS_URL:-http://127.0.0.1:9090}"
PROM_STEP="15s"
PROM_QUERY_NAMES=("up" "openward_service_up" "peer_rx_rate" "peer_tx_rate" "endpoint_changes")
PROM_QUERIES=(
  "up"
  "openward_service_up"
  "rate(openward_peer_receive_bytes_total[1m])"
  "rate(openward_peer_transmit_bytes_total[1m])"
  "increase(openward_peer_endpoint_changes_total[1m])"
)

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

journal_unreadable() {
  echo "journal illisible : lance via sg systemd-journal -c '...' ou reconnecte-toi apres usermod -aG systemd-journal" >&2
  exit 1
}

info() {
  echo "$*"
}

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || fail "$1 is required"
}

usage() {
  cat <<EOF
usage: $0 [--apply] [--label real|benign] [--duration seconds] [--settle seconds]
  Scenario: ${SCENARIO} (default label: ${DEFAULT_LABEL}, default settle: ${DEFAULT_SETTLE}s)
  Dry run by default. --apply performs the scenario action.
  --settle waits that many seconds after the scenario end before collection.
EOF
}

collect_only_usage() {
  cat <<EOF
usage: $0 --scenario NAME --label real|benign --start ISO --end ISO [--settle seconds]
  Rebuild a run file for an event that already happened. Read-only toward the system.
EOF
}

setup_scenario() {
  SCENARIO="$1"
  DEFAULT_LABEL="$2"
  DEFAULT_DURATION="$3"
  MAX_DURATION="${4:-}"
  DEFAULT_SETTLE="${5:-0}"
}

resolve_options() {
  if [[ -z "$LABEL" ]]; then
    LABEL="$DEFAULT_LABEL"
  fi
  case "$LABEL" in
    real|benign) ;;
    *) fail "--label must be real or benign, got '$LABEL'" ;;
  esac
  if [[ -z "$DURATION" ]]; then
    DURATION="$DEFAULT_DURATION"
  fi
  if [[ -n "$DURATION" ]]; then
    if [[ ! "$DURATION" =~ ^[0-9]+$ ]] || (( DURATION <= 0 )); then
      fail "--duration must be a positive integer"
    fi
    if [[ -n "$MAX_DURATION" ]] && (( DURATION > MAX_DURATION )); then
      fail "--duration must be at most ${MAX_DURATION}s"
    fi
  fi
  if [[ -z "$SETTLE" ]]; then
    SETTLE="$DEFAULT_SETTLE"
  fi
  if [[ ! "$SETTLE" =~ ^[0-9]+$ ]]; then
    fail "--settle must be a non-negative integer"
  fi
  SETTLE_SECONDS="$SETTLE"
}

parse_args() {
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --apply)
        APPLY=1
        shift
        ;;
      --label)
        [[ $# -ge 2 ]] || fail "--label needs a value"
        LABEL="$2"
        shift 2
        ;;
      --label=*)
        LABEL="${1#*=}"
        shift
        ;;
      --duration)
        [[ $# -ge 2 ]] || fail "--duration needs a value"
        DURATION="$2"
        shift 2
        ;;
      --duration=*)
        DURATION="${1#*=}"
        shift
        ;;
      --settle)
        [[ $# -ge 2 ]] || fail "--settle needs a value"
        SETTLE="$2"
        shift 2
        ;;
      --settle=*)
        SETTLE="${1#*=}"
        shift
        ;;
      -h|--help)
        usage
        exit 0
        ;;
      *)
        fail "unknown argument: $1"
        ;;
    esac
  done
  resolve_options
}

install_traps() {
  trap cleanup EXIT
  trap 'on_signal 130' INT
  trap 'on_signal 143' TERM
  trap 'on_signal 129' HUP
}

on_signal() {
  local code="$1"
  if (( SETTLING == 1 )); then
    SETTLE_INTERRUPTED=1
    if [[ -n "${SETTLE_SLEEP_PID:-}" ]]; then
      kill "$SETTLE_SLEEP_PID" 2>/dev/null || true
    fi
    return 0
  fi
  restore_state
  exit "$code"
}

cleanup() {
  local status=$?
  restore_state
  if [[ -n "${TMP_DIR:-}" && -d "$TMP_DIR" ]]; then
    rm -rf "$TMP_DIR"
  fi
  exit "$status"
}

# nginx is stopped and started only through systemctl. No other sudo use exists.
nginx_ctl() {
  if (( EUID == 0 )); then
    systemctl "$@"
  else
    sudo systemctl "$@"
  fi
}

restore_state() {
  if (( RESTORE_NEEDED == 1 )); then
    info "restoring nginx"
    if nginx_ctl start nginx; then
      RESTORE_NEEDED=0
    else
      echo "WARN: failed to restore nginx; run: sudo systemctl start nginx" >&2
    fi
  fi
}

require_nginx_privilege() {
  if (( EUID != 0 )); then
    require_cmd sudo
  fi
}

begin_run() {
  resolve_options
  install_traps
  TMP_DIR="$(mktemp -d)"
  require_cmd systemctl
  if ! systemctl is-active --quiet wardbell; then
    fail "wardbell is not active; refusing to run"
  fi
  if ! systemctl is-active --quiet openward; then
    fail "openward is not active; refusing to run"
  fi
  RUN_ID="$(date -u +%Y%m%dT%H%M%SZ)-${SCENARIO}"
  info "run id: $RUN_ID (scenario=$SCENARIO label=$LABEL apply=$APPLY settle=${SETTLE_SECONDS}s)"
}

record_start() {
  START_ISO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  START_EPOCH="$(date -u +%s)"
}

record_end() {
  END_ISO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  END_EPOCH="$(date -u +%s)"
}

record_collect_until() {
  COLLECT_UNTIL_ISO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  COLLECT_UNTIL_EPOCH="$(date -u +%s)"
}

# settle_wait waits after the scenario end so the sliding Wardbell window and
# late resolution are captured. It prints the remaining time every 60 seconds.
# INT, TERM or HUP during the wait stops waiting and lets collection continue.
settle_wait() {
  local remaining="$SETTLE_SECONDS"
  local step
  SETTLING=1
  SETTLE_INTERRUPTED=0
  if (( remaining > 0 )); then
    info "settling for ${remaining}s after the scenario end (Ctrl-C to collect now)"
  fi
  while (( remaining > 0 && SETTLE_INTERRUPTED == 0 )); do
    if (( remaining > 60 )); then
      step=60
    else
      step="$remaining"
    fi
    info "settle remaining: ${remaining}s"
    sleep "$step" &
    SETTLE_SLEEP_PID=$!
    wait "$SETTLE_SLEEP_PID" || true
    SETTLE_SLEEP_PID=""
    remaining=$((remaining - step))
  done
  SETTLING=0
  if (( SETTLE_INTERRUPTED == 1 )); then
    info "settle interrupted; collecting now"
  fi
  record_collect_until
}

wait_for_enter() {
  local prompt="$1"
  printf '%s' "$prompt"
  if ! read -r _; then
    fail "no Enter received"
  fi
}

# confirm_short_window returns 0 to keep a manual run whose window was too
# short, and 1 to discard it.
confirm_short_window() {
  local elapsed="$1"
  echo "WARNING: scenario window is ${elapsed}s (<${SHORT_MANUAL_WINDOW_SECONDS}s); no action was probably recorded." >&2
  printf 'keep this run? [y/N] '
  local answer=""
  if ! read -r answer; then
    answer=""
  fi
  case "$answer" in
    y|Y|yes|YES) return 0 ;;
    *) return 1 ;;
  esac
}

normalize_iso() {
  local input="$1" epoch
  [[ -n "$input" ]] || return 1
  if [[ ! "$input" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?(Z|[+-][0-9]{2}:[0-9]{2})$ ]]; then
    return 1
  fi
  epoch="$(date -u -d "$input" +%s 2>/dev/null)" || return 1
  date -u -d "@$epoch" +%Y-%m-%dT%H:%M:%SZ
}

# collect_trace writes ~/wardbell-runs/<run id>.json with the journal lines and
# Prometheus query_range responses for [scenario_start - 120s, collect_until].
collect_trace() {
  if [[ -z "$START_ISO" || -z "$END_ISO" ]]; then
    fail "collect_trace requires record_start and record_end"
  fi
  if [[ -z "$COLLECT_UNTIL_ISO" || -z "$COLLECT_UNTIL_EPOCH" ]]; then
    fail "collect_trace requires collect_until; call settle_wait or collect_only"
  fi
  case "$PROMETHEUS_URL" in
    http://*|https://*) ;;
    *) fail "PROMETHEUS_URL must start with http:// or https://" ;;
  esac
  require_cmd journalctl
  require_cmd curl
  require_cmd python3
  [[ -n "$TMP_DIR" && -d "$TMP_DIR" ]] || fail "missing temporary directory"

  local query_start_epoch=$((START_EPOCH - PREROLL_SECONDS))
  local query_start_iso
  query_start_iso="$(date -u -d "@$query_start_epoch" +%Y-%m-%dT%H:%M:%SZ)"

  local journal_file="$TMP_DIR/journal.txt"
  local journal_json="$TMP_DIR/journal.json"
  local journal_cat_err="$TMP_DIR/journal-cat.err"
  local journal_json_err="$TMP_DIR/journal-json.err"
  local journal_access_pattern='No journal files were opened due to insufficient permissions|not seeing messages from other users'
  # Lines stay for compatibility. Entries add timestamps from journalctl -o
  # json. Both queries must be readable; otherwise fail before any trace file
  # is written.
  if ! journalctl -u wardbell --since "$query_start_iso" --until "$COLLECT_UNTIL_ISO" --no-pager -o cat >"$journal_file" 2>"$journal_cat_err"; then
    journal_unreadable
  fi
  if grep -qEi -- "$journal_access_pattern" "$journal_file" "$journal_cat_err"; then
    journal_unreadable
  fi
  if ! journalctl -u wardbell --since "$query_start_iso" --until "$COLLECT_UNTIL_ISO" --no-pager -o json >"$journal_json" 2>"$journal_json_err"; then
    journal_unreadable
  fi
  if grep -qEi -- "$journal_access_pattern" "$journal_json" "$journal_json_err"; then
    journal_unreadable
  fi

  local i name out
  : >"$TMP_DIR/queries.tsv"
  for i in "${!PROM_QUERY_NAMES[@]}"; do
    name="${PROM_QUERY_NAMES[$i]}"
    out="$TMP_DIR/$name.json"
    if ! curl -fsS --max-time 10 --get \
      --data-urlencode "query=${PROM_QUERIES[$i]}" \
      --data-urlencode "start=$query_start_epoch" \
      --data-urlencode "end=$COLLECT_UNTIL_EPOCH" \
      --data-urlencode "step=$PROM_STEP" \
      -o "$out" "$PROMETHEUS_URL/api/v1/query_range"; then
      fail "prometheus query_range failed for $name"
    fi
    printf '%s\t%s\n' "$name" "${PROM_QUERIES[$i]}" >>"$TMP_DIR/queries.tsv"
  done

  local git_sha
  git_sha="$(git -C "$REPO_ROOT" rev-parse HEAD 2>/dev/null || true)"
  if [[ -z "$git_sha" ]]; then
    git_sha="unknown"
  fi

  mkdir -p "$HOME/wardbell-runs"
  local run_file="$HOME/wardbell-runs/$RUN_ID.json"
  if ! python3 - "$run_file" "$journal_file" "$journal_json" "$TMP_DIR" "$SCENARIO" "$LABEL" \
    "$START_ISO" "$END_ISO" "$START_EPOCH" "$END_EPOCH" \
    "$SETTLE_SECONDS" "$COLLECT_UNTIL_ISO" "$COLLECT_UNTIL_EPOCH" \
    "$query_start_iso" "$query_start_epoch" "$git_sha" \
    "$PROMETHEUS_URL" "$PROM_STEP" "$RUN_ID" <<'PY'
import datetime
import json
import os
import sys

(
    run_file,
    journal_file,
    journal_json,
    tmp_dir,
    scenario,
    label,
    start,
    end,
    start_epoch,
    end_epoch,
    settle_seconds,
    collect_until,
    collect_until_epoch,
    query_start,
    query_start_epoch,
    git_sha,
    prom_url,
    step,
    run_id,
) = sys.argv[1:20]

with open(journal_file, encoding="utf-8", errors="replace") as handle:
    journal_lines = handle.read().splitlines()

journal_entries = []
with open(journal_json, encoding="utf-8", errors="replace") as handle:
    for raw_line in handle:
        raw_line = raw_line.strip()
        if not raw_line:
            continue
        record = json.loads(raw_line)
        realtime = record.get("__REALTIME_TIMESTAMP")
        if realtime is None:
            raise ValueError("journal entry is missing __REALTIME_TIMESTAMP")
        seconds, micros = divmod(int(realtime), 1_000_000)
        timestamp = datetime.datetime.fromtimestamp(seconds, tz=datetime.timezone.utc).replace(microsecond=micros)
        if timestamp.microsecond:
            ts = timestamp.strftime("%Y-%m-%dT%H:%M:%S.%fZ")
        else:
            ts = timestamp.strftime("%Y-%m-%dT%H:%M:%SZ")
        message = record.get("MESSAGE", "")
        if isinstance(message, list):
            message = bytes(message).decode("utf-8", errors="replace")
        elif not isinstance(message, str):
            message = str(message)
        journal_entries.append({"ts": ts, "message": message})

queries = {}
with open(os.path.join(tmp_dir, "queries.tsv"), encoding="utf-8") as handle:
    for row in handle:
        row = row.rstrip("\n")
        if not row:
            continue
        name, query = row.split("\t", 1)
        with open(os.path.join(tmp_dir, name + ".json"), encoding="utf-8") as response_file:
            response = json.load(response_file)
        queries[name] = {"query": query, "response": response}

payload = {
    "scenario": scenario,
    "label": label,
    "run_id": run_id,
    "start": start,
    "end": end,
    "start_unix": int(start_epoch),
    "end_unix": int(end_epoch),
    "scenario_start": start,
    "scenario_end": end,
    "settle_seconds": int(settle_seconds),
    "collect_until": collect_until,
    "collect_until_unix": int(collect_until_epoch),
    "git_sha": git_sha,
    "journal": {
        "unit": "wardbell",
        "since": query_start,
        "until": collect_until,
        "lines": journal_lines,
        "entries": journal_entries,
    },
    "prometheus": {
        "url": prom_url,
        "step": step,
        "start": int(query_start_epoch),
        "end": int(collect_until_epoch),
        "queries": queries,
    },
}

with open(run_file, "w", encoding="utf-8") as output:
    json.dump(payload, output, indent=2, sort_keys=True)
    output.write("\n")
PY
  then
    fail "failed to write run file"
  fi
  if [[ ! -s "$journal_file" && ! -s "$journal_json" ]]; then
    echo "WARN: journal window is empty for unit wardbell; trace written with no journal entries" >&2
  fi
  info "run file: $run_file"
}

# collect_only rebuilds a run file for an event that already happened. It is
# read-only: it does not check service state, change services or call sudo.
collect_only() {
  local scenario="" label="" start_input="" end_input="" settle_input=""
  while [[ $# -gt 0 ]]; do
    case "$1" in
      --scenario)
        [[ $# -ge 2 ]] || fail "--scenario needs a value"
        scenario="$2"
        shift 2
        ;;
      --scenario=*)
        scenario="${1#*=}"
        shift
        ;;
      --label)
        [[ $# -ge 2 ]] || fail "--label needs a value"
        label="$2"
        shift 2
        ;;
      --label=*)
        label="${1#*=}"
        shift
        ;;
      --start)
        [[ $# -ge 2 ]] || fail "--start needs a value"
        start_input="$2"
        shift 2
        ;;
      --start=*)
        start_input="${1#*=}"
        shift
        ;;
      --end)
        [[ $# -ge 2 ]] || fail "--end needs a value"
        end_input="$2"
        shift 2
        ;;
      --end=*)
        end_input="${1#*=}"
        shift
        ;;
      --settle)
        [[ $# -ge 2 ]] || fail "--settle needs a value"
        settle_input="$2"
        shift 2
        ;;
      --settle=*)
        settle_input="${1#*=}"
        shift
        ;;
      -h|--help)
        collect_only_usage
        exit 0
        ;;
      *)
        fail "unknown argument: $1"
        ;;
    esac
  done

  [[ -n "$scenario" ]] || fail "--scenario is required"
  [[ "$scenario" =~ ^[A-Za-z0-9_.-]+$ ]] || fail "--scenario must be a simple name"
  [[ -n "$label" ]] || fail "--label is required"
  case "$label" in
    real|benign) ;;
    *) fail "--label must be real or benign, got '$label'" ;;
  esac
  [[ -n "$start_input" ]] || fail "--start is required"
  [[ -n "$end_input" ]] || fail "--end is required"
  local start_iso end_iso start_epoch end_epoch
  start_iso="$(normalize_iso "$start_input")" || fail "--start must be an ISO timestamp"
  end_iso="$(normalize_iso "$end_input")" || fail "--end must be an ISO timestamp"
  start_epoch="$(date -u -d "$start_iso" +%s)"
  end_epoch="$(date -u -d "$end_iso" +%s)"
  if (( end_epoch < start_epoch )); then
    fail "--end must not be before --start"
  fi
  settle_input="${settle_input:-0}"
  if [[ ! "$settle_input" =~ ^[0-9]+$ ]]; then
    fail "--settle must be a non-negative integer"
  fi

  install_traps
  TMP_DIR="$(mktemp -d)"
  SCENARIO="$scenario"
  LABEL="$label"
  SETTLE_SECONDS="$settle_input"
  START_ISO="$start_iso"
  START_EPOCH="$start_epoch"
  END_ISO="$end_iso"
  END_EPOCH="$end_epoch"
  COLLECT_UNTIL_EPOCH=$((end_epoch + SETTLE_SECONDS))
  COLLECT_UNTIL_ISO="$(date -u -d "@$COLLECT_UNTIL_EPOCH" +%Y-%m-%dT%H:%M:%SZ)"
  RUN_ID="$(date -u +%Y%m%dT%H%M%SZ)-${SCENARIO}"
  info "run id: $RUN_ID (scenario=$SCENARIO label=$LABEL collect_only=true)"
  collect_trace
}
