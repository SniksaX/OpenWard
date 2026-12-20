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
if ! lab_namespace_exists "$namespace"; then
  fail "lab-guest namespace $namespace is not up; run sudo $LAB_DIR/netns.sh up lab-guest"
fi
guest_ip="$(lab_iface_ipv4 "$namespace" wg)" || fail "cannot read the lab-guest WireGuard address in $namespace"
guest_ip="${guest_ip%%/*}"

if ! rule="$(lab_guest_rule)"; then
  fail "cannot read the guest_to_all rule from backend/src/firewall/firewall.go"
fi
source_range="$(printf '%s\n' "$rule" | sed -n '1p')"
destination="$(printf '%s\n' "$rule" | sed -n '2p')"
if [[ "$destination" != "10.200.200.0/24" ]]; then
  fail "guest_to_all destination is '$destination', expected 10.200.200.0/24; update the lab scanner"
fi
if [[ ! "$source_range" =~ ^10\.200\.200\.([0-9]+)-10\.200\.200\.([0-9]+)$ ]]; then
  fail "unexpected guest_to_all source range '$source_range'"
fi
source_first="${BASH_REMATCH[1]}"
source_last="${BASH_REMATCH[2]}"
if [[ ! "$guest_ip" =~ ^10\.200\.200\.([0-9]+)$ ]]; then
  fail "unexpected lab-guest address '$guest_ip' (expected 10.200.200.200-254)"
fi
guest_octet="${BASH_REMATCH[1]}"
if (( guest_octet < source_first || guest_octet > source_last )); then
  fail "lab-guest address $guest_ip is outside the guest_to_all source range $source_range"
fi

# All unicast hosts in 10.200.200.0/24 that the guest_to_all rule drops, except
# the host itself (10.200.200.1, which is INPUT and never increments the
# FORWARD drop counter) and the guest's own address.
targets=()
for ((octet = 2; octet <= 254; octet++)); do
  if [[ "$octet" == "$guest_octet" ]]; then
    continue
  fi
  targets+=("10.200.200.$octet")
done

lab_confirm_yes "This sends slow guest DROP probes from $guest_ip for ${DURATION}s. Type yes to continue: "

record_start
info "scanning ${#targets[@]} guest DROP targets for ${DURATION}s (ping + TCP/80, at most 50 packets/s)"
deadline=$(( $(date -u +%s) + DURATION ))
while (( $(date -u +%s) < deadline )); do
  for target in "${targets[@]}"; do
    lab_as_root ip netns exec "$namespace" ping -c 1 -W 1 "$target" >/dev/null 2>&1 &
    lab_as_root ip netns exec "$namespace" timeout 1 bash -c "exec 3<>/dev/tcp/$target/80" >/dev/null 2>&1 &
    # 25 target pairs/s times (1 ping + 1 TCP SYN) keeps the maximum at 50 pps.
    sleep 0.04
  done
done
wait || true
record_end
lab_log_window

lab_verify_increase "increase(openward_firewall_drops_total{rule=\"guest_to_all\"}[${DURATION}s])" \
  "openward_firewall_drops_total{rule=\"guest_to_all\"} during lab_guest_scan"
settle_wait
lab_collect_only
