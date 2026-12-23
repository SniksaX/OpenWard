#!/usr/bin/env bash
# Benign lab scenario: the same device moves to a new network. Mid-window,
# lab-admin gets an address in a /16 it never used and a new WireGuard port. The
# previous address, port and endpoint come back only after the trace is
# collected, so the way back is not a flap inside the window.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PROMETHEUS_URL="${PROMETHEUS_URL:-http://localhost:9090}"
# shellcheck source=../common.sh
source "$LAB_DIR/../common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

setup_scenario "lab_admin_travel" "benign" 240 300 900
parse_args "$@"
if [[ "$LABEL" != "benign" ]]; then
  fail "lab_admin_travel must use label benign"
fi
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: same device, new network: would move lab-admin to 10.<b>.1.2 (never-used
  /16, b in 78-127) with a new WireGuard port at the midpoint of a ${DURATION}s
  window and verify openward_peer_endpoint_new_ip_total{peer="lab-admin"} via
  the Prometheus API.
  - requires lab-admin up for at least 20 minutes and --apply plus an interactive "yes"
  - records the window in ~/wardbell-runs/lab-windows.tsv and collects with collect_only.sh
  - settle: ${SETTLE_SECONDS}s after the window ends; Ctrl-C during settle collects
  - restores the previous address, port and endpoint after the collection
EOF
  exit 0
fi

lab_require_hostname
lab_require_privilege
require_cmd wg

namespace="$(lab_namespace_for lab-admin)"
n="$(lab_peer_index lab-admin)"
hostveth="$(lab_host_veth_for "$n")"
veth="$(lab_peer_veth_for "$n")"
lab_detect_host
lab_require_host_route "before lab_admin_travel"
lab_require_admin_ready

ns_wg() {
  lab_as_root ip netns exec "$namespace" wg "$@"
}

old_ip="$(lab_iface_ipv4 "$namespace" "$veth")" || fail "cannot read the current lab-admin veth address in $namespace"
if [[ ! "$old_ip" =~ ^10\.77\.1\.[0-9]+$ ]]; then
  fail "unexpected lab-admin source address '$old_ip' (expected 10.77.1.x); run netns.sh down then up for lab-admin"
fi
old_port="$(ns_wg show wg listen-port)" || fail "cannot read the lab-admin WireGuard port"
[[ "$old_port" =~ ^[0-9]+$ ]] || fail "unexpected lab-admin WireGuard port '$old_port'"
# One line "<public key> <endpoint>" per peer; the lab config has one peer.
peer_line="$(ns_wg show wg endpoints)" || fail "cannot read the lab-admin WireGuard endpoint"
read -r peer_key old_endpoint <<<"$peer_line"
if [[ "$peer_line" == *$'\n'* || ! "$old_endpoint" =~ ^10\.77\.1\.1:[0-9]+$ ]]; then
  fail "lab-admin must have exactly one WireGuard peer with endpoint 10.77.1.1:<port>"
fi

travel_active=0
b=""

# restore_travel is idempotent and also undoes a half-applied move.
restore_travel() {
  local failed=0
  (( travel_active == 1 )) || return 0
  info "restoring lab-admin to $old_ip, port $old_port"
  lab_as_root ip -n "$namespace" addr del "10.$b.1.2/24" dev "$veth" 2>/dev/null || true
  lab_as_root ip -n "$namespace" addr add "$old_ip/24" dev "$veth" 2>/dev/null || true
  ns_wg set wg listen-port "$old_port" peer "$peer_key" endpoint "$old_endpoint" || failed=1
  lab_as_root ip addr del "10.$b.1.1/24" dev "$hostveth" 2>/dev/null || true
  [[ "$(lab_iface_ipv4 "$namespace" "$veth")" == "$old_ip" ]] || failed=1
  if [[ "$(lab_as_root ip -o -4 addr show dev "$hostveth" 2>/dev/null)" == *" 10.$b.1.1/"* ]]; then
    failed=1
  fi
  if (( failed == 1 )); then
    echo "WARN: lab-admin was not fully restored; run: $LAB_DIR/netns.sh down lab-admin && $LAB_DIR/netns.sh up lab-admin" >&2
    return 1
  fi
  travel_active=0
}
lab_extend_cleanup restore_travel

lab_confirm_yes "This moves the same lab-admin device from $old_ip to a never-used network mid-window, then restores it. Type yes to continue: "
b="$(lab_allocate_network)"
new_port="$(lab_random_port "$old_port" "$LAB_PORT")"

first=$((DURATION / 2))
second=$((DURATION - first))
record_start
info "lab-admin move scheduled for the middle of a ${DURATION}s window ($old_ip:$old_port -> 10.$b.1.2:$new_port)"
lab_sleep "$first"
info "moving lab-admin to 10.$b.1.2, port $new_port"
travel_active=1
lab_as_root ip addr add "10.$b.1.1/24" dev "$hostveth"
lab_as_root ip -n "$namespace" addr del "$old_ip/24" dev "$veth"
lab_as_root ip -n "$namespace" addr add "10.$b.1.2/24" dev "$veth"
# One command: no packet can leave with the new address and the old port.
ns_wg set wg listen-port "$new_port" peer "$peer_key" endpoint "10.$b.1.1:$LAB_PORT"
lab_sleep "$second"
record_end
lab_log_window
lab_require_host_route "after the lab-admin move"

lab_verify_increase "increase(openward_peer_endpoint_new_ip_total{peer=\"lab-admin\"}[${DURATION}s])" \
  "openward_peer_endpoint_new_ip_total for lab-admin during lab_admin_travel"
settle_wait
lab_collect_only
restore_travel || fail "lab-admin was not restored"
lab_require_host_route "after lab_admin_travel"
