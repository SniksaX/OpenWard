#!/usr/bin/env bash
# Create or remove the lab network namespaces for the disposable lab peers.
# Only the lab veth, its 10.77.<n>.1/24 address, namespaces and the peer's own
# interface inside its namespace are touched. The host WireGuard interface,
# host routes and existing peers are never changed.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
FAULT_DIR="$(cd "$LAB_DIR/.." && pwd)"
# shellcheck source=../common.sh
source "$FAULT_DIR/common.sh"
# shellcheck source=common.sh
source "$LAB_DIR/common.sh"

LAB_IFACE=""
LAB_PORT=""
CLEANUP_NAMES=()

usage() {
  cat <<USAGE
usage: $0 up|down|status <lab-admin|lab-guest|lab-gamer|lab-employee|lab-server>...
  up      create the namespace, veth pair, WireGuard interface and peer route
  down    remove the lab namespace, veth pair and its 10.77.<n>.1/24 address
  status  print namespace, veth, state and route status without changing anything
USAGE
}

cleanup() {
  local status=$? name
  if (( ${#CLEANUP_NAMES[@]} > 0 )); then
    for name in "${CLEANUP_NAMES[@]}"; do
      teardown_peer "$name" >/dev/null 2>&1 || true
    done
  fi
  exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM
trap 'exit 129' HUP

# teardown_peer is idempotent and uses only the allowed host operations: the
# veth and its 10.77.<n>.1/24 address, plus the namespace itself.
teardown_peer() {
  local name="$1" n namespace hostveth hostcidr
  n="$(lab_peer_index "$name")" || return 1
  namespace="$(lab_namespace_for "$name")"
  hostveth="$(lab_host_veth_for "$n")"
  hostcidr="$(lab_host_cidr_for "$n")"
  lab_as_root ip addr del "$hostcidr" dev "$hostveth" 2>/dev/null || true
  lab_as_root ip link del "$hostveth" 2>/dev/null || true
  lab_as_root ip netns del "$namespace" 2>/dev/null || true
  lab_remove_up_epoch "$name"
  return 0
}

add_cleanup_name() {
  local name="$1" existing
  for existing in "${CLEANUP_NAMES[@]:-}"; do
    if [[ "$existing" == "$name" ]]; then
      return 0
    fi
  done
  CLEANUP_NAMES+=("$name")
}

# detect_lab_iface finds the one interface carrying 10.200.200.1. Nothing about
# the interface name is assumed.
detect_lab_iface() {
  local found
  found="$(lab_as_root ip -o addr show | awk '$3 == "inet" && $4 ~ /^10\.200\.200\.1\// { name = $2; sub(/@.*/, "", name); print name }')"
  if [[ -z "$found" ]]; then
    return 1
  fi
  if (( $(printf '%s\n' "$found" | wc -l) != 1 )); then
    return 1
  fi
  printf '%s\n' "$found"
}

detect_listen_port() {
  local iface="$1" port
  port="$(lab_as_root wg show "$iface" listen-port)" || return 1
  port="${port//[[:space:]]/}"
  [[ "$port" =~ ^[0-9]+$ ]] || return 1
  (( port > 0 && port < 65536 )) || return 1
  printf '%s\n' "$port"
}

route_ok() {
  local iface="$1" output
  output="$(lab_as_root ip route get 10.200.200.2 2>/dev/null)" || return 1
  [[ "$output" == *" dev $iface "* || "$output" == *" dev $iface" ]]
}

route_or_fail() {
  local name="$1" action="$2"
  if ! route_ok "$LAB_IFACE"; then
    teardown_peer "$name" >/dev/null 2>&1 || true
    fail "host route to 10.200.200.2 stopped using lab interface $LAB_IFACE during $action for $name; peer torn down"
  fi
}

# strip_peer_config keeps only the keys wg(8) accepts, like wg-quick strip.
# wg-quick is not used: on Ubuntu 25.10 and later an AppArmor profile confines
# it and denies reading /etc/openward-lab, even as root.
strip_peer_config() {
  # shellcheck disable=SC2016 # awk program, not shell expansion
  lab_as_root awk '
    /^[[:space:]]*\[/ { print; next }
    {
      line = $0
      sub(/#.*/, "", line)
      if (line !~ /=/) next
      key = line
      sub(/[[:space:]]*=.*/, "", key)
      gsub(/^[[:space:]]+/, "", key)
      key = tolower(key)
      if (key == "privatekey" || key == "listenport" || key == "fwmark" || key == "publickey" ||
          key == "presharedkey" || key == "allowedips" || key == "endpoint" || key == "persistentkeepalive") {
        print line
      }
    }' "$1"
}

# transform_peer_config prints the stripped config with each Peer Endpoint
# replaced by the lab veth gateway and PersistentKeepalive forced to 25.
# The private key is passed only through variables and pipes; it is never
# printed or logged.
transform_peer_config() {
  local stripped="$1" endpoint="$2"
  printf '%s\n' "$stripped" | awk -v endpoint="$endpoint" '
    function flush_peer() {
      if (in_peer) {
        if (!added_endpoint) {
          print "Endpoint = " endpoint
        }
        print "PersistentKeepalive = 25"
        in_peer = 0
        added_endpoint = 0
      }
    }
    BEGIN { in_peer = 0; added_endpoint = 0 }
    /^[[:space:]]*\[/ {
      flush_peer()
      if ($0 ~ /^[[:space:]]*\[Peer\][[:space:]]*$/) {
        in_peer = 1
        added_endpoint = 0
      }
      print
      next
    }
    in_peer && /^[[:space:]]*Endpoint[[:space:]]*=/ {
      if (!added_endpoint) {
        print "Endpoint = " endpoint
        added_endpoint = 1
      }
      next
    }
    in_peer && /^[[:space:]]*PersistentKeepalive[[:space:]]*=/ {
      next
    }
    { print }
    END { flush_peer() }
  '
}

peer_addresses() {
  local conf="$1"
  lab_as_root awk -F= '/^[[:space:]]*Address[[:space:]]*=/{ sub(/^[^=]*=[[:space:]]*/, ""); print; exit }' "$conf"
}

bring_up_peer() {
  local name="$1" n namespace hostveth peerveth hostcidr nscidr conf stripped prepared addresses address endpoint
  n="$(lab_peer_index "$name")"
  namespace="$(lab_namespace_for "$name")"
  hostveth="$(lab_host_veth_for "$n")"
  peerveth="$(lab_peer_veth_for "$n")"
  hostcidr="$(lab_host_cidr_for "$n")"
  nscidr="$(lab_ns_cidr_for "$n")"

  route_or_fail "$name" "up (before)"
  conf="$(lab_validate_config_file "$name")"
  stripped="$(strip_peer_config "$conf")"
  if [[ "$stripped" != *"[Peer]"* ]]; then
    fail "peer config $conf has no [Peer] section"
  fi
  addresses="$(peer_addresses "$conf")"
  if [[ -z "${addresses//[[:space:]]/}" ]]; then
    fail "peer config $conf has no Address"
  fi
  endpoint="10.77.$n.1:$LAB_PORT"

  prepared="$(transform_peer_config "$stripped" "$endpoint")"
  if ! grep -q "^Endpoint = 10\.77\.$n\.1:$LAB_PORT$" <<<"$prepared" || ! grep -q '^PersistentKeepalive = 25$' <<<"$prepared"; then
    fail "failed to prepare lab WireGuard config for $name"
  fi

  lab_as_root ip netns add "$namespace"
  add_cleanup_name "$name"
  lab_as_root ip link add "$hostveth" type veth peer name "$peerveth"
  lab_as_root ip link set "$peerveth" netns "$namespace"
  lab_as_root ip addr add "$hostcidr" dev "$hostveth"
  lab_as_root ip link set "$hostveth" up
  lab_as_root ip -n "$namespace" link set lo up
  lab_as_root ip -n "$namespace" addr add "$nscidr" dev "$peerveth"
  lab_as_root ip -n "$namespace" link set "$peerveth" up
  lab_as_root ip -n "$namespace" link add wg type wireguard
  # Through a pipe, like wg-quick itself (wg setconf ... /dev/fd/N): no
  # temporary file and no path that an AppArmor profile could refuse.
  printf '%s\n' "$prepared" | lab_as_root ip netns exec "$namespace" wg setconf wg /dev/stdin
  prepared=""

  local IFS=','
  for address in $addresses; do
    address="${address#"${address%%[![:space:]]*}"}"
    address="${address%"${address##*[![:space:]]}"}"
    [[ -n "$address" ]] || continue
    [[ "$address" == */* ]] || address="$address/32"
    lab_as_root ip -n "$namespace" addr add "$address" dev wg
  done

  lab_as_root ip -n "$namespace" link set wg up
  # Address = 10.200.200.<peer>/24 normally creates the connected route
  # already; accept that route or replace it with the explicit lab route.
  if ! lab_as_root ip -n "$namespace" route add 10.200.200.0/24 dev wg 2>/dev/null; then
    lab_as_root ip -n "$namespace" route replace 10.200.200.0/24 dev wg
  fi
  lab_write_up_epoch "$name"
  route_or_fail "$name" "up (after)"
}

down_peer() {
  local name="$1"
  add_cleanup_name "$name"
  route_or_fail "$name" "down (before)"
  teardown_peer "$name"
  route_or_fail "$name" "down (after)"
}

status_peer() {
  local name="$1" n namespace hostveth up_epoch route
  n="$(lab_peer_index "$name")"
  namespace="$(lab_namespace_for "$name")"
  hostveth="$(lab_host_veth_for "$n")"
  local ns_state="absent" veth_state="absent" addr_state="absent"
  lab_namespace_exists "$namespace" && ns_state="present"
  lab_as_root ip link show dev "$hostveth" >/dev/null 2>&1 && veth_state="present"
  lab_as_root ip -o -4 addr show dev "$hostveth" 2>/dev/null | grep -q "10.77.$n.1/24" && addr_state="present"
  up_epoch="$(lab_read_up_epoch "$name" 2>/dev/null || true)"
  [[ -n "$up_epoch" ]] || up_epoch="none"
  if [[ -n "$LAB_IFACE" ]] && route_ok "$LAB_IFACE"; then
    route="ok"
  else
    route="failed"
  fi
  printf '%s: namespace=%s host_veth=%s host_address=%s up_since=%s route=%s\n' \
    "$name" "$ns_state" "$veth_state" "$addr_state" "$up_epoch" "$route"
}

if [[ $# -lt 1 ]]; then
  usage >&2
  exit 1
fi
action="$1"
shift
case "$action" in
  up|down|status) ;;
  -h|--help)
    usage
    exit 0
    ;;
  *)
    fail "unknown action '$action' (use up, down or status)"
    ;;
esac
if [[ $# -lt 1 ]]; then
  fail "at least one peer name is required"
fi
for name in "$@"; do
  lab_validate_peer_name "$name"
done

lab_require_hostname
lab_require_privilege
require_cmd ip
require_cmd hostname

if [[ "$action" == "status" ]]; then
  if iface="$(detect_lab_iface)"; then
    LAB_IFACE="$iface"
  fi
  for name in "$@"; do
    status_peer "$name"
  done
  exit 0
fi

if ! LAB_IFACE="$(detect_lab_iface)"; then
  for name in "$@"; do
    teardown_peer "$name" >/dev/null 2>&1 || true
  done
  fail "cannot detect the lab WireGuard interface carrying 10.200.200.1; peers torn down"
fi

if [[ "$action" == "up" ]]; then
  require_cmd wg
  if ! LAB_PORT="$(detect_listen_port "$LAB_IFACE")"; then
    fail "cannot read the listening port of lab interface $LAB_IFACE with wg show listen-port"
  fi
  for name in "$@"; do
    bring_up_peer "$name"
  done
else
  for name in "$@"; do
    add_cleanup_name "$name"
  done
  for name in "$@"; do
    down_peer "$name"
  done
fi
# Successful completion must not trigger the rollback trap on exit.
CLEANUP_NAMES=()
