#!/usr/bin/env bash
# Benign attack-lab control: the selected disposable lab peers stay up and
# silent so the lab environment itself is represented in the trace set.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PROMETHEUS_URL="${PROMETHEUS_URL:-http://localhost:9090}"
# shellcheck source=../common.sh
source "$LAB_DIR/../common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

peer_spec="lab-admin,lab-guest"
remaining_args=()
while [[ $# -gt 0 ]]; do
  case "$1" in
    --peers)
      [[ $# -ge 2 ]] || fail "--peers needs a value"
      peer_spec="$2"
      shift 2
      ;;
    --peers=*)
      peer_spec="${1#*=}"
      shift
      ;;
    *)
      remaining_args+=("$1")
      shift
      ;;
  esac
done

setup_scenario "lab_peers_idle" "benign" 240 300 900
parse_args "${remaining_args[@]}"
if [[ "$LABEL" != "benign" ]]; then
  fail "lab_peers_idle must use label benign"
fi
[[ -n "$peer_spec" ]] || fail "--peers needs at least one peer"

peer_list=()
IFS=',' read -ra peer_list <<< "$peer_spec"
for i in "${!peer_list[@]}"; do
  peer="${peer_list[$i]//[[:space:]]/}"
  [[ -n "$peer" ]] || fail "--peers must not contain an empty peer name"
  lab_validate_peer_name "$peer"
  peer_list[$i]="$peer"
done
if (( ${#peer_list[@]} == 0 )); then
  fail "--peers needs at least one peer"
fi
peer_display="$(IFS=,; echo "${peer_list[*]}")"

begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: would keep ${peer_display} up and silent for ${DURATION}s.
  - requires these peers up and --apply plus an interactive "yes"
  - records the window in ~/wardbell-runs/lab-windows.tsv and collects with collect_only.sh
  - settle: ${SETTLE_SECONDS}s after the window ends; Ctrl-C during settle collects
EOF
  exit 0
fi

lab_require_hostname
lab_require_privilege
for name in "${peer_list[@]}"; do
  namespace="$(lab_namespace_for "$name")"
  if ! lab_namespace_exists "$namespace"; then
    fail "$name namespace $namespace is not up; run sudo $LAB_DIR/netns.sh up $name"
  fi
done

lab_confirm_yes "This records a ${DURATION}s silent window for ${peer_display}. Type yes to continue: "
record_start
info "lab peers idle for ${DURATION}s (${peer_display})"
sleep "$DURATION" &
wait "$!" || true
record_end
lab_log_window
settle_wait
lab_collect_only
