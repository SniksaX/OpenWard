#!/usr/bin/env bash
# Negative control: no action, record a quiet window.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"

setup_scenario "idle_control" "benign" 900 "" 0
parse_args "$@"
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: would record a ${DURATION}s idle control window with no action.
  - no service is changed and no trace file is written in dry-run mode
  - settle: ${SETTLE_SECONDS}s after the window ends
EOF
  exit 0
fi

info "idle control: no action for ${DURATION}s"
record_start
sleep "$DURATION" &
wait "$!" || true
record_end
settle_wait
collect_trace
