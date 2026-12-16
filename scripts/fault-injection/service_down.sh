#!/usr/bin/env bash
# Real trace scenario: stop nginx for a bounded interval, then start it again.
# Dry-run unless --apply is given. --apply asks for an interactive "yes".
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=common.sh
source "$SCRIPT_DIR/common.sh"

setup_scenario "service_down" "real" 90 300 600
parse_args "$@"
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: would stop nginx for ${DURATION}s and then start it.
  - requires --apply and an interactive "yes" confirmation
  - no service is changed and no trace file is written in dry-run mode
  - restoration on interruption is handled by the trap once nginx is stopped
  - settle: ${SETTLE_SECONDS}s after nginx is restarted; Ctrl-C during settle collects
EOF
  exit 0
fi

require_nginx_privilege
printf 'This stops nginx for up to %ss. Type yes to continue: ' "$DURATION"
if ! read -r confirmation; then
  fail "confirmation not given; nginx was not stopped"
fi
if [[ "$confirmation" != "yes" ]]; then
  fail "confirmation was not yes; nginx was not stopped"
fi

record_start
RESTORE_NEEDED=1
info "stopping nginx for ${DURATION}s"
nginx_ctl stop nginx
sleep "$DURATION" &
wait "$!" || true
nginx_ctl start nginx
RESTORE_NEEDED=0
record_end
info "nginx is running again"
settle_wait
collect_trace
