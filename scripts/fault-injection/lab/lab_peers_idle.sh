#!/usr/bin/env bash
# Benign attack-lab control: both disposable lab peers stay up and silent so
# the lab environment itself is represented in the trace set.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PROMETHEUS_URL="${PROMETHEUS_URL:-http://localhost:9090}"
# shellcheck source=../common.sh
source "$LAB_DIR/../common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

setup_scenario "lab_peers_idle" "benign" 240 300 900
parse_args "$@"
if [[ "$LABEL" != "benign" ]]; then
  fail "lab_peers_idle must use label benign"
fi
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: would keep lab-admin and lab-guest up and silent for ${DURATION}s.
  - requires both peers up and --apply plus an interactive "yes"
  - records the window in ~/wardbell-runs/lab-windows.tsv and collects with collect_only.sh
  - settle: ${SETTLE_SECONDS}s after the window ends; Ctrl-C during settle collects
EOF
  exit 0
fi

lab_require_hostname
lab_require_privilege
for name in lab-admin lab-guest; do
  namespace="$(lab_namespace_for "$name")"
  if ! lab_namespace_exists "$namespace"; then
    fail "$name namespace $namespace is not up; run sudo $LAB_DIR/netns.sh up $name"
  fi
done

lab_confirm_yes "This records a ${DURATION}s silent window for lab-admin and lab-guest. Type yes to continue: "
record_start
info "lab peers idle for ${DURATION}s"
sleep "$DURATION" &
wait "$!" || true
record_end
lab_log_window
settle_wait
lab_collect_only
