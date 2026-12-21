#!/usr/bin/env bash
# Real attack-lab scenario: a disposable guest peer probes only addresses that
# the real guest_to_all DROP rule covers. This is scripted lab traffic against
# disposable peers, never a scanner against third parties.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PROMETHEUS_URL="${PROMETHEUS_URL:-http://localhost:9090}"
# shellcheck source=../common.sh
source "$LAB_DIR/../common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

setup_scenario "lab_guest_scan" "real" 240 300 900
parse_args "$@"
if [[ "$LABEL" != "real" ]]; then
  fail "lab_guest_scan must use label real"
fi
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: would send one ping and one bash /dev/tcp connection (timeout 1s) per
  target from lab-guest for ${DURATION}s. Targets are the guest DROP destinations
  read from firewall.go: 10.200.200.0/24 excluding 10.200.200.1, the network
  and broadcast addresses, and the lab-guest address, at most 50 packets/second.
  - requires lab-guest up and --apply plus an interactive "yes"
  - verifies openward_firewall_drops_total{rule="guest_to_all"} via the Prometheus API
  - records the window in ~/wardbell-runs/lab-windows.tsv and collects with collect_only.sh
  - settle: ${SETTLE_SECONDS}s after the window ends; Ctrl-C during settle collects
EOF
  exit 0
fi

lab_require_hostname
lab_require_privilege
require_cmd python3

name="lab-guest"
namespace="$(lab_namespace_for "$name")"
if ! guest_ip="$(lab_iface_ipv4 "$namespace" wg)"; then
  fail "lab-guest namespace $namespace is not up or has no WireGuard address; run sudo $LAB_DIR/netns.sh up lab-guest"
fi
guest_ip="${guest_ip%%/*}"

if ! target_output="$(lab_rule_targets guest_to_all "$guest_ip")"; then
  fail "cannot build guest_to_all targets from backend/src/firewall/firewall.go"
fi
targets=()
while IFS= read -r target; do
  [[ -n "$target" ]] && targets+=("$target")
done <<<"$target_output"
if (( ${#targets[@]} == 0 )); then
  fail "no guest_to_all targets found"
fi

lab_confirm_yes "This sends slow guest DROP probes from $guest_ip for ${DURATION}s. Type yes to continue: "

record_start
info "scanning ${#targets[@]} guest DROP targets for ${DURATION}s in one namespace invocation (ping + TCP/80, at most 50 packets/s)"
lab_probe_targets "$namespace" "$DURATION" "${targets[@]}"
record_end
lab_log_window

lab_verify_increase "increase(openward_firewall_drops_total{rule=\"guest_to_all\"}[${DURATION}s])" \
  "openward_firewall_drops_total{rule=\"guest_to_all\"} during lab_guest_scan"
settle_wait
lab_collect_only
