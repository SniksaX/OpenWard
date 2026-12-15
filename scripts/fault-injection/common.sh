#!/usr/bin/env bash
# Shared helpers for Wardbell fault-injection scenarios. Every scenario is a
# dry run unless --apply is given. The trap restores nginx if a run is
# interrupted after it was stopped.
set -euo pipefail

FAULT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$FAULT_DIR/../.." && pwd)"

APPLY=0
LABEL=""
DURATION=""
SCENARIO=""
DEFAULT_LABEL=""
DEFAULT_DURATION=""
MAX_DURATION=""
RUN_ID=""
TMP_DIR=""
START_ISO=""
END_ISO=""
START_EPOCH=""
END_EPOCH=""
RESTORE_NEEDED=0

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

info() {
  echo "$*"
}

require_cmd() {
  command -v "$1" >/dev/null 2>&1 || fail "$1 is required"
}

usage() {
  cat <<EOF
usage: $0 [--apply] [--label real|benign] [--duration seconds]
  Scenario: ${SCENARIO} (default label: ${DEFAULT_LABEL})
  Dry run by default. --apply performs the scenario action.
EOF
}

setup_scenario() {
  SCENARIO="$1"
  DEFAULT_LABEL="$2"
  DEFAULT_DURATION="$3"
  MAX_DURATION="${4:-}"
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
  trap 'restore_state; exit 130' INT
  trap 'restore_state; exit 143' TERM
  trap 'restore_state; exit 129' HUP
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
  info "run id: $RUN_ID (scenario=$SCENARIO label=$LABEL apply=$APPLY)"
}

record_start() {
  START_ISO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  START_EPOCH="$(date -u +%s)"
}

record_end() {
  END_ISO="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  END_EPOCH="$(date -u +%s)"
}

wait_for_enter() {
  local prompt="$1"
  printf '%s' "$prompt"
  if ! read -r _; then
    fail "no Enter received"
  fi
}

# collect_trace writes ~/wardbell-runs/<run id>.json with the journal lines and
# Prometheus query_range responses for the [start, end] window.
collect_trace() {
  if [[ -z "$START_ISO" || -z "$END_ISO" ]]; then
    fail "collect_trace requires record_start and record_end"
  fi
  case "$PROMETHEUS_URL" in
    http://*|https://*) ;;
    *) fail "PROMETHEUS_URL must start with http:// or https://" ;;
  esac
  require_cmd journalctl
  require_cmd curl
  require_cmd python3
  [[ -n "$TMP_DIR" && -d "$TMP_DIR" ]] || fail "missing temporary directory"

  local journal_file="$TMP_DIR/journal.txt"
  if ! journalctl -u wardbell --since "$START_ISO" --until "$END_ISO" --no-pager -o cat >"$journal_file"; then
    fail "journalctl failed for unit wardbell"
  fi

  local i name out
  : >"$TMP_DIR/queries.tsv"
  for i in "${!PROM_QUERY_NAMES[@]}"; do
    name="${PROM_QUERY_NAMES[$i]}"
    out="$TMP_DIR/$name.json"
    if ! curl -fsS --max-time 10 --get \
      --data-urlencode "query=${PROM_QUERIES[$i]}" \
      --data-urlencode "start=$START_EPOCH" \
      --data-urlencode "end=$END_EPOCH" \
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
  if ! python3 - "$run_file" "$journal_file" "$TMP_DIR" "$SCENARIO" "$LABEL" \
    "$START_ISO" "$END_ISO" "$START_EPOCH" "$END_EPOCH" "$git_sha" \
    "$PROMETHEUS_URL" "$PROM_STEP" "$RUN_ID" <<'PY'
import json
import os
import sys

(
    run_file,
    journal_file,
    tmp_dir,
    scenario,
    label,
    start,
    end,
    start_epoch,
    end_epoch,
    git_sha,
    prom_url,
    step,
    run_id,
) = sys.argv[1:14]

with open(journal_file, encoding="utf-8", errors="replace") as handle:
    journal_lines = handle.read().splitlines()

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
    "git_sha": git_sha,
    "journal": {
        "unit": "wardbell",
        "since": start,
        "until": end,
        "lines": journal_lines,
    },
    "prometheus": {
        "url": prom_url,
        "step": step,
        "start": int(start_epoch),
        "end": int(end_epoch),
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
  info "run file: $run_file"
}
