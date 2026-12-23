#!/usr/bin/env bash
# Benign lab scenario: the same device gets a new IP on the same network. The
# lab-admin source address moves mid-window inside 10.77.1.0/24, with the same
# WireGuard port, so the real endpoint-new-IP metric records a new IP. The
# lab-admin peer must already be up for at least 20 minutes; the first
# connection is itself a new IP and must not be counted as the scenario.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
export PROMETHEUS_URL="${PROMETHEUS_URL:-http://localhost:9090}"
# shellcheck source=../common.sh
source "$LAB_DIR/../common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

setup_scenario "lab_admin_roam" "benign" 240 300 900
parse_args "$@"
if [[ "$LABEL" != "benign" ]]; then
  fail "lab_admin_roam must use label benign"
fi
begin_run

if (( APPLY == 0 )); then
  cat <<EOF
DRY RUN: same device, same network, new IP: would move the lab-admin source
  address to a never-used address in 10.77.1.2-254 at the midpoint of a
  ${DURATION}s window and verify
  openward_peer_endpoint_new_ip_total{peer="lab-admin"} via the Prometheus API.
  - requires lab-admin up for at least 20 minutes and --apply plus an interactive "yes"
  - records the window in ~/wardbell-runs/lab-windows.tsv and collects with collect_only.sh
  - settle: ${SETTLE_SECONDS}s after the window ends; Ctrl-C during settle collects
EOF
  exit 0
fi

lab_require_hostname
lab_require_privilege

name="lab-admin"
n="$(lab_peer_index "$name")"
namespace="$(lab_namespace_for "$name")"
veth="$(lab_peer_veth_for "$n")"
lab_detect_host
lab_require_host_route "before lab_admin_roam"
lab_require_admin_ready

current_ip="$(lab_iface_ipv4 "$namespace" "$veth")" || fail "cannot read the current lab-admin veth address in $namespace"
if [[ ! "$current_ip" =~ ^10\.77\.1\.([0-9]+)$ ]]; then
  fail "unexpected lab-admin source address '$current_ip' (expected 10.77.1.2-254)"
fi
current_octet="${BASH_REMATCH[1]}"
if (( current_octet < 2 || current_octet > 254 )); then
  fail "lab-admin source address '$current_ip' is outside 10.77.1.2-254"
fi

used_file="$(lab_used_file "$name")"
if [[ -e "$used_file" ]]; then
  lab_ensure_private_file "$used_file"
  used_content="$(lab_as_root cat "$used_file")"
else
  used_content=""
fi
declare -A used=()
while IFS= read -r line; do
  [[ -n "$line" ]] || continue
  entry="${line%%/*}"
  octet=""
  if [[ "$entry" =~ ^10\.77\.1\.([0-9]+)$ ]]; then
    octet="${BASH_REMATCH[1]}"
  elif [[ "$entry" =~ ^([0-9]+)$ ]]; then
    octet="${BASH_REMATCH[1]}"
  fi
  if [[ -n "$octet" ]] && (( octet >= 2 && octet <= 254 )); then
    used["$octet"]=1
  fi
done <<<"$used_content"

current_in_file=0
if [[ -n "${used[$current_octet]:-}" ]]; then
  current_in_file=1
else
  used["$current_octet"]=1
fi
if (( ${#used[@]} >= 253 )); then
  fail "no unused source address left in 10.77.1.2-254 for lab-admin (epuise); see $used_file"
fi

start=$((RANDOM % 253))
new_octet=""
for ((offset = 0; offset < 253; offset++)); do
  candidate=$((2 + (start + offset) % 253))
  if [[ -z "${used[$candidate]:-}" ]]; then
    new_octet="$candidate"
    break
  fi
done
if [[ -z "$new_octet" ]]; then
  fail "no unused source address left in 10.77.1.2-254 for lab-admin (epuise)"
fi
new_ip="10.77.1.$new_octet"

lab_confirm_yes "This moves the same lab-admin device from $current_ip to $new_ip on the same network mid-window. Type yes to continue: "

lab_ensure_private_file "$used_file"
if (( current_in_file == 0 )); then
  printf '%s\n' "$current_ip" | lab_as_root tee -a "$used_file" >/dev/null
fi
printf '%s\n' "$new_ip" | lab_as_root tee -a "$used_file" >/dev/null

first=$((DURATION / 2))
second=$((DURATION - first))
record_start
info "lab-admin source change scheduled for the middle of a ${DURATION}s window (${current_ip} -> ${new_ip})"
if (( first > 0 )); then
  sleep "$first"
fi
info "changing lab-admin source address to $new_ip"
lab_as_root ip -n "$namespace" addr del "${current_ip}/24" dev "$veth"
lab_as_root ip -n "$namespace" addr add "${new_ip}/24" dev "$veth"
if (( second > 0 )); then
  sleep "$second"
fi
record_end
lab_log_window
lab_require_host_route "after lab_admin_roam"

lab_verify_increase "increase(openward_peer_endpoint_new_ip_total{peer=\"lab-admin\"}[${DURATION}s])" \
  "openward_peer_endpoint_new_ip_total for lab-admin during lab_admin_roam"
settle_wait
lab_collect_only
