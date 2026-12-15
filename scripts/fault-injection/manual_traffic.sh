#!/usr/bin/env bash
# Manual real-world benign scenario: a large legitimate transfer from an admin peer.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"

setup_scenario "manual_traffic" "benign" "" ""
parse_args "$@"
begin_run
if [[ -n "$DURATION" ]]; then
  fail "--duration is not used by manual_traffic"
fi

cat <<'EOF'
Instructions:
1. On an admin peer, start a large legitimate transfer to the server
   (for example a large scp or curl download/upload that runs for a few minutes).
2. Press Enter when the transfer starts.
3. Press Enter after the transfer has finished.
EOF
if (( APPLY == 0 )); then
  info "DRY RUN: no instructions will be waited on and no trace file is written."
  exit 0
fi

wait_for_enter "Press Enter when the large transfer starts: "
record_start
wait_for_enter "Press Enter when the large transfer has ended: "
record_end
collect_trace
