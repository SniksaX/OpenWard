#!/usr/bin/env bash
# Manual real-world scenario: a phone moves from Wi-Fi to 4G.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"

setup_scenario "manual_endpoint_change" "real" "" "" 900
parse_args "$@"
begin_run
if [[ -n "$DURATION" ]]; then
  fail "--duration is not used by manual_endpoint_change"
fi

cat <<'EOF'
Instructions:
1. On the phone peer, keep WireGuard connected and disable Wi-Fi, then enable
   mobile data so the tunnel reconnects from a 4G endpoint.
2. Press Enter when you start the switch.
3. Press Enter after the phone has reconnected on the new endpoint.
EOF
if (( APPLY == 0 )); then
  info "DRY RUN: no instructions will be waited on and no trace file is written."
  info "settle: ${SETTLE_SECONDS}s after the scenario ends; Ctrl-C during settle collects"
  exit 0
fi

wait_for_enter "Press Enter when the phone switch starts: "
record_start
wait_for_enter "Press Enter when the phone has reconnected: "
record_end
elapsed=$((END_EPOCH - START_EPOCH))
if (( elapsed < SHORT_MANUAL_WINDOW_SECONDS )); then
  if ! confirm_short_window "$elapsed"; then
    info "run discarded"
    exit 0
  fi
fi
settle_wait
collect_trace
