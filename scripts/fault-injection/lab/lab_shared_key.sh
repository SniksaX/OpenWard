#!/usr/bin/env bash
# Real attack-lab scenario: two machines use the lab-admin key at the same time.
# lab-admin stays unchanged. A clone namespace on its own network uses the same
# config, and both ping the server, so the server endpoint alternates.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PROMETHEUS_URL="${PROMETHEUS_URL:-http://localhost:9090}"
# shellcheck source=../common.sh
source "$LAB_DIR/../common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

setup_scenario "lab_shared_key" "real" 240 300 900
parse_args "$@"
if [[ "$LABEL" != "real" ]]; then
  fail "lab_shared_key must use label real"
fi
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: two machines, one key: would start a second namespace ow-lab-clone on
  10.<b>.1.0/24 (never-used /16, b in 78-127) with the lab-admin config, ping
  10.200.200.1 once per second from both for ${DURATION}s, remove the clone, verify
  openward_peer_endpoint_new_ip_total{peer="lab-admin"} and measure
  openward_peer_endpoint_flaps_total{peer="lab-admin"} via the Prometheus API.
  - requires lab-admin up for at least 20 minutes and --apply plus an interactive "yes"
  - records the window in ~/wardbell-runs/lab-windows.tsv and collects with collect_only.sh
  - settle: ${SETTLE_SECONDS}s after the window ends; Ctrl-C during settle collects
EOF
  exit 0
fi

lab_require_hostname
lab_require_privilege
require_cmd wg

admin_namespace="$(lab_namespace_for lab-admin)"
clone_namespace="ow-lab-clone"
# Interface names are limited to 15 characters.
clone_hostveth="ow-vclone"
clone_veth="ow-vclone-ns"
lab_detect_host
lab_require_host_route "before lab_shared_key"
lab_require_admin_ready

clone_exists() {
  lab_namespace_exists "$clone_namespace" || lab_as_root ip link show dev "$clone_hostveth" >/dev/null 2>&1
}
if clone_exists; then
  fail "a clone from an earlier run is still present; run: sudo ip link del $clone_hostveth; sudo ip netns del $clone_namespace"
fi

conf="$(lab_validate_config_file lab-admin)"
addresses="$(peer_addresses "$conf")"
[[ -n "${addresses//[[:space:]]/}" ]] || fail "peer config $conf has no Address"

clone_active=0
b=""
ping_run_file="$TMP_DIR/ping-running"
ping_pids=()

# start_ping_loop pings the server once per second from one namespace. The loop
# stops when the run file is gone, so no signal has to reach a root process
# through sudo. The deadline ends it even if this script is killed with SIGKILL.
start_ping_loop() {
  # shellcheck disable=SC2016 # expanded by the inner bash
  local loop='deadline=$(( $(date -u +%s) + $2 )); while [[ -e "$1" ]] && (( $(date -u +%s) < deadline )); do ping -c 1 -W 1 10.200.200.1 >/dev/null 2>&1 & sleep 1; done; wait || true'
  lab_as_root ip netns exec "$1" bash -c "$loop" lab-ping "$ping_run_file" "$((DURATION + 30))" &
  ping_pids+=("$!")
}

# remove_clone is idempotent and also removes a half-created clone.
remove_clone() {
  local pid
  (( clone_active == 1 )) || return 0
  info "removing the lab-admin clone"
  rm -f "$ping_run_file"
  for pid in "${ping_pids[@]}"; do
    wait "$pid" 2>/dev/null || true
  done
  lab_as_root ip addr del "10.$b.1.1/24" dev "$clone_hostveth" 2>/dev/null || true
  lab_as_root ip link del "$clone_hostveth" 2>/dev/null || true
  lab_as_root ip netns del "$clone_namespace" 2>/dev/null || true
  if clone_exists; then
    echo "WARN: the clone was not removed; run: sudo ip link del $clone_hostveth; sudo ip netns del $clone_namespace" >&2
    return 1
  fi
  clone_active=0
}
lab_extend_cleanup remove_clone

create_clone() {
  local stripped prepared address port
  local -a address_list
  stripped="$(strip_peer_config "$conf")"
  [[ "$stripped" == *"[Peer]"* ]] || fail "peer config $conf has no [Peer] section"
  prepared="$(transform_peer_config "$stripped" "10.$b.1.1:$LAB_PORT")"
  stripped=""
  port="$(lab_random_port "$admin_port" "$LAB_PORT")"

  clone_active=1
  lab_as_root ip netns add "$clone_namespace"
  lab_as_root ip link add "$clone_hostveth" type veth peer name "$clone_veth"
  lab_as_root ip link set "$clone_veth" netns "$clone_namespace"
  lab_as_root ip addr add "10.$b.1.1/24" dev "$clone_hostveth"
  lab_as_root ip link set "$clone_hostveth" up
  lab_as_root ip -n "$clone_namespace" link set lo up
  lab_as_root ip -n "$clone_namespace" addr add "10.$b.1.2/24" dev "$clone_veth"
  lab_as_root ip -n "$clone_namespace" link set "$clone_veth" up
  lab_as_root ip -n "$clone_namespace" link add wg type wireguard
  printf '%s\n' "$prepared" | lab_as_root ip netns exec "$clone_namespace" wg setconf wg /dev/stdin
  prepared=""
  lab_as_root ip netns exec "$clone_namespace" wg set wg listen-port "$port"
  IFS=',' read -ra address_list <<<"$addresses"
  for address in "${address_list[@]}"; do
    address="${address//[[:space:]]/}"
    [[ -n "$address" ]] || continue
    [[ "$address" == */* ]] || address="$address/32"
    lab_as_root ip -n "$clone_namespace" addr add "$address" dev wg
  done
  lab_as_root ip -n "$clone_namespace" link set wg up
  # A /24 peer address already creates this route.
  lab_as_root ip -n "$clone_namespace" route replace 10.200.200.0/24 dev wg
}

admin_port="$(lab_as_root ip netns exec "$admin_namespace" wg show wg listen-port)" || fail "cannot read the lab-admin WireGuard port"

lab_confirm_yes "This uses the lab-admin key from a second namespace for ${DURATION}s, then removes it. Type yes to continue: "
b="$(lab_allocate_network)"

record_start
info "lab-admin and its clone on 10.$b.1.2 share one key for ${DURATION}s"
create_clone
lab_require_host_route "after the clone creation"
: >"$ping_run_file"
start_ping_loop "$admin_namespace"
# Half a second apart, so each side is the latest sender about half the time.
sleep 0.5
start_ping_loop "$clone_namespace"
lab_sleep "$DURATION"
clone_removed=1
remove_clone || clone_removed=0
record_end
lab_log_window
(( clone_removed == 1 )) || fail "the lab-admin clone was not removed"
lab_require_host_route "after lab_shared_key"

# The clone appears at the very start of the window. The extra minute keeps a
# scrape from before the clone in range; without it the increase could read 0.
range="$((DURATION + 60))s"
lab_verify_increase "increase(openward_peer_endpoint_new_ip_total{peer=\"lab-admin\"}[$range])" \
  "openward_peer_endpoint_new_ip_total for lab-admin during lab_shared_key"
# The flap increase is a measurement, not a check: a run where no flap is seen is
# the hardest one to detect, and dropping it would bias the evaluation.
if ! flaps="$(lab_query_increase "increase(openward_peer_endpoint_flaps_total{peer=\"lab-admin\"}[$range])" \
  "openward_peer_endpoint_flaps_total for lab-admin during lab_shared_key")"; then
  echo "WARN: flap increase could not be measured, trace kept" >&2
elif [[ "$flaps" == "0" ]]; then
  echo "WARN: measured flap increase=0, trace kept" >&2
else
  info "measured flap increase=$flaps"
fi
settle_wait
lab_collect_only
