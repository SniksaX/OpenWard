#!/usr/bin/env bash
# Real attack-lab scenario: lab-server probes only the destinations covered by
# the server_to_admin and server_to_humans mirror DROP rules.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PROMETHEUS_URL="${PROMETHEUS_URL:-http://localhost:9090}"
# shellcheck source=../common.sh
source "$LAB_DIR/../common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

setup_scenario "lab_server_mirror" "real" 240 300 900
parse_args "$@"
if [[ "$LABEL" != "real" ]]; then
  fail "lab_server_mirror must use label real"
fi
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: would send one ping and one bash /dev/tcp connection (timeout 1s,
  TCP/80) per target from lab-server for ${DURATION}s in one namespace bash
  invocation. Targets come from the server_to_admin and server_to_humans
  destination ranges in firewall.go (mirror signal), excluding 10.200.200.1,
  .0, .255 and the lab-server address, at most 50 packets/second.
  - requires lab-server up and --apply plus an interactive "yes"
  - verifies openward_firewall_drops_total for both rules via the Prometheus API
  - records the window in ~/wardbell-runs/lab-windows.tsv and collects with collect_only.sh
  - settle: ${SETTLE_SECONDS}s after the window ends; Ctrl-C during settle collects
EOF
  exit 0
fi

lab_require_hostname
lab_require_privilege
require_cmd python3

name="lab-server"
namespace="$(lab_namespace_for "$name")"
if ! peer_ip="$(lab_iface_ipv4 "$namespace" wg)"; then
  fail "lab-server namespace $namespace is not up or has no WireGuard address; run sudo $LAB_DIR/netns.sh up lab-server"
fi
peer_ip="${peer_ip%%/*}"
rules=(server_to_admin server_to_humans)
targets=()
for rule in "${rules[@]}"; do
  if ! rule_targets="$(lab_rule_targets "$rule" "$peer_ip")"; then
    fail "cannot build $rule targets from backend/src/firewall/firewall.go"
  fi
  while IFS= read -r target; do
    [[ -n "$target" ]] && targets+=("$target")
  done <<<"$rule_targets"
done
if (( ${#targets[@]} == 0 )); then
  fail "no server mirror targets found"
fi

lab_confirm_yes "This sends slow server mirror probes from $peer_ip for ${DURATION}s. Type yes to continue: "
record_start
info "scanning ${#targets[@]} server mirror targets (server_to_admin, server_to_humans) for ${DURATION}s in one namespace invocation"
lab_probe_targets "$namespace" "$DURATION" "${targets[@]}"
record_end
lab_log_window

for rule in "${rules[@]}"; do
  lab_verify_increase "increase(openward_firewall_drops_total{rule=\"$rule\"}[${DURATION}s])" \
    "openward_firewall_drops_total{rule=\"$rule\"} during lab_server_mirror"
done
settle_wait
lab_collect_only
