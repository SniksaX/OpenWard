# Shared helpers for the attack lab scripts. The scripts default to
# /etc/openward-lab, root-owned 600. OPENWARD_LAB_CONFIG_DIR is only a test and
# local-development override; the ownership check still applies to the default
# directory.
set -euo pipefail

LAB_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LAB_FAULT_DIR="$(cd "$LAB_DIR/.." && pwd)"
LAB_REPO_ROOT="$(cd "$LAB_FAULT_DIR/../.." && pwd)"
LAB_CONFIG_DIR="${OPENWARD_LAB_CONFIG_DIR:-/etc/openward-lab}"
LAB_PROMETHEUS_URL="${LAB_PROMETHEUS_URL:-${PROMETHEUS_URL:-http://localhost:9090}}"

lab_peer_index() {
  case "$1" in
    lab-admin) echo 1 ;;
    lab-guest) echo 2 ;;
    lab-gamer) echo 3 ;;
    lab-employee) echo 4 ;;
    lab-server) echo 5 ;;
    *) return 1 ;;
  esac
}

lab_validate_peer_name() {
  lab_peer_index "$1" >/dev/null || fail "unknown lab peer '$1' (expected lab-admin, lab-guest, lab-gamer, lab-employee or lab-server)"
}

lab_namespace_for() {
  echo "ow-$1"
}

lab_host_veth_for() {
  echo "ow-veth-$1"
}

lab_peer_veth_for() {
  echo "ow-veth-$1-ns"
}

lab_host_cidr_for() {
  echo "10.77.$1.1/24"
}

lab_ns_cidr_for() {
  echo "10.77.$1.2/24"
}

lab_peer_config() {
  echo "$LAB_CONFIG_DIR/$1.conf"
}

lab_up_file() {
  echo "$LAB_CONFIG_DIR/up-$1"
}

lab_used_file() {
  echo "$LAB_CONFIG_DIR/used-$1"
}

lab_as_root() {
  if (( EUID == 0 )); then
    "$@"
  else
    sudo "$@"
  fi
}

lab_require_hostname() {
  local actual
  actual="$(hostname)" || fail "cannot determine hostname"
  if [[ "$actual" != "vps-ded0d41e" ]]; then
    fail "this lab script only runs on hostname vps-ded0d41e (got '$actual')"
  fi
}

lab_require_privilege() {
  if (( EUID != 0 )); then
    command -v sudo >/dev/null 2>&1 || fail "sudo is required for lab networking and state files"
  fi
}

lab_validate_config_file() {
  local name="$1" conf mode owner
  conf="$(lab_peer_config "$name")"
  [[ -f "$conf" ]] || fail "missing peer config $conf; copy it from the dashboard as root with mode 600"
  mode="$(stat -c '%a' "$conf")" || fail "cannot read mode of $conf"
  [[ "$mode" == "600" ]] || fail "peer config $conf must be mode 600, got $mode"
  if [[ "$LAB_CONFIG_DIR" == "/etc/openward-lab" ]]; then
    owner="$(stat -c '%u' "$conf")" || fail "cannot read owner of $conf"
    [[ "$owner" == "0" ]] || fail "peer config $conf must be owned by root"
  fi
  printf '%s\n' "$conf"
}

lab_ensure_private_file() {
  local file="$1" mode owner
  if [[ ! -e "$file" ]]; then
    lab_as_root install -m 600 /dev/null "$file"
    return 0
  fi
  mode="$(stat -c '%a' "$file")" || fail "cannot read mode of $file"
  [[ "$mode" == "600" ]] || fail "state file $file must be mode 600, got $mode"
  if [[ "$LAB_CONFIG_DIR" == "/etc/openward-lab" ]]; then
    owner="$(stat -c '%u' "$file")" || fail "cannot read owner of $file"
    [[ "$owner" == "0" ]] || fail "state file $file must be owned by root"
  fi
}

lab_write_up_epoch() {
  local name="$1" file now
  file="$(lab_up_file "$name")"
  lab_ensure_private_file "$file"
  now="$(date -u +%s)"
  printf '%s\n' "$now" | lab_as_root tee "$file" >/dev/null
}

lab_remove_up_epoch() {
  lab_as_root rm -f "$(lab_up_file "$1")" 2>/dev/null || true
}

lab_read_up_epoch() {
  local file ts
  file="$(lab_up_file "$1")"
  [[ -f "$file" ]] || return 1
  ts="$(lab_as_root cat "$file" 2>/dev/null)" || return 1
  ts="${ts//[[:space:]]/}"
  [[ "$ts" =~ ^[0-9]+$ ]] || return 1
  printf '%s\n' "$ts"
}

lab_namespace_exists() {
  lab_as_root ip netns exec "$1" true >/dev/null 2>&1
}

# lab_iface_ipv4 prints the first IPv4 address of a device inside a namespace,
# without the prefix length.
lab_iface_ipv4() {
  local namespace="$1" device="$2" output
  output="$(lab_as_root ip -n "$namespace" -o -4 addr show dev "$device" 2>/dev/null)" || return 1
  printf '%s\n' "$output" | awk '$3 == "inet" { sub(/\/.*/, "", $4); print $4; exit }'
}

# lab_firewall_rule prints the source range and destination of one rule from
# firewall.go on two lines. This keeps lab target lists tied to the real DROP
# rules instead of duplicated constants.
lab_firewall_rule() {
  local rule_id="$1"
  python3 - "$LAB_REPO_ROOT/backend/src/firewall/firewall.go" "$rule_id" <<'PY'
import re
import sys

path, rule_id = sys.argv[1], sys.argv[2]
marker = 'ID: "' + rule_id + '"'
line = ""
with open(path, encoding="utf-8") as handle:
    for line in handle:
        if marker in line:
            break
    else:
        print("rule " + rule_id + " not found", file=sys.stderr)
        sys.exit(1)
source = re.search(r'Source:\s*"([^"]+)"', line)
destination = re.search(r'Destination:\s*"([^"]+)"', line)
if not source or not destination:
    print("rule " + rule_id + " is missing Source or Destination", file=sys.stderr)
    sys.exit(1)
print(source.group(1))
print(destination.group(1))
PY
}

# lab_guest_rule keeps the original guest_to_all helper for callers that use it.
lab_guest_rule() {
  lab_firewall_rule guest_to_all
}

# lab_rule_targets prints every unicast target in a rule's destination range,
# excluding 10.200.200.1, .0, .255 and the source peer's own address. The
# source range and destination are read from firewall.go and the source IP is
# validated against the rule's source range.
lab_rule_targets() {
  local rule_id="$1" own_ip="$2" rule source_range destination
  local source_first source_last own_octet dest_first dest_last octet
  rule="$(lab_firewall_rule "$rule_id")" || fail "cannot read firewall rule $rule_id from firewall.go"
  source_range="$(printf '%s\n' "$rule" | sed -n '1p')"
  destination="$(printf '%s\n' "$rule" | sed -n '2p')"
  if [[ ! "$source_range" =~ ^10\.200\.200\.([0-9]+)-10\.200\.200\.([0-9]+)$ ]]; then
    fail "unexpected $rule_id source range '$source_range'"
  fi
  source_first="${BASH_REMATCH[1]}"
  source_last="${BASH_REMATCH[2]}"
  if [[ ! "$own_ip" =~ ^10\.200\.200\.([0-9]+)$ ]]; then
    fail "unexpected source address '$own_ip' for $rule_id"
  fi
  own_octet="${BASH_REMATCH[1]}"
  if (( own_octet < 10#${source_first} || own_octet > 10#${source_last} )); then
    fail "source address $own_ip is outside the $rule_id source range $source_range"
  fi
  if [[ "$destination" =~ ^10\.200\.200\.([0-9]+)-10\.200\.200\.([0-9]+)$ ]]; then
    dest_first=$((10#${BASH_REMATCH[1]}))
    dest_last=$((10#${BASH_REMATCH[2]}))
  elif [[ "$destination" == "10.200.200.0/24" ]]; then
    dest_first=0
    dest_last=255
  else
    fail "unsupported $rule_id destination '$destination'"
  fi
  if (( dest_first < 0 || dest_last > 255 || dest_first > dest_last )); then
    fail "invalid $rule_id destination '$destination'"
  fi
  for ((octet = dest_first; octet <= dest_last; octet++)); do
    if (( octet == 0 || octet == 1 || octet == 255 || octet == own_octet )); then
      continue
    fi
    printf '10.200.200.%s\n' "$octet"
  done
}

lab_log_window() {
  local file="$HOME/wardbell-runs/lab-windows.tsv"
  mkdir -p "$HOME/wardbell-runs"
  printf '%s\t%s\t%s\t%s\n' "$SCENARIO" "$LABEL" "$START_ISO" "$END_ISO" >> "$file"
}

# lab_collect_only delegates collection to collect_only.sh as required for the
# lab scenarios.
lab_collect_only() {
  PROMETHEUS_URL="${PROMETHEUS_URL:-$LAB_PROMETHEUS_URL}" \
    "$LAB_FAULT_DIR/collect_only.sh" \
    --scenario "$SCENARIO" \
    --label "$LABEL" \
    --start "$START_ISO" \
    --end "$END_ISO" \
    --settle "$SETTLE_SECONDS"
}

# lab_verify_increase queries the Prometheus HTTP API (not the token-protected
# metrics endpoint) and requires a strictly positive increase for the scenario
# window.
lab_verify_increase() {
  local query="$1" description="$2" url output value
  require_cmd curl
  require_cmd python3
  url="${LAB_PROMETHEUS_URL%/}/api/v1/query"
  output="$(mktemp)"
  if ! curl -fsS --max-time 10 --get --data-urlencode "query=$query" -o "$output" "$url"; then
    rm -f "$output"
    fail "prometheus verification failed for $description (query: $query)"
  fi
  if ! value="$(python3 - "$output" "$description" <<'PY'
import json
import math
import sys

path, description = sys.argv[1], sys.argv[2]
try:
    with open(path, encoding="utf-8") as handle:
        data = json.load(handle)
except Exception as exc:
    print(f"invalid Prometheus JSON for {description}: {exc}", file=sys.stderr)
    sys.exit(1)
if data.get("status") != "success":
    print(f"Prometheus status for {description} is not success", file=sys.stderr)
    sys.exit(1)
if data.get("data", {}).get("resultType") != "vector":
    print(f"Prometheus result for {description} is not a vector", file=sys.stderr)
    sys.exit(1)
total = 0.0
for item in data.get("data", {}).get("result", []):
    value = item.get("value", [None, None])
    if not isinstance(value, list) or len(value) != 2:
        print(f"invalid Prometheus sample for {description}", file=sys.stderr)
        sys.exit(1)
    try:
        total += float(value[1])
    except (TypeError, ValueError):
        print(f"non-numeric Prometheus sample for {description}", file=sys.stderr)
        sys.exit(1)
if not math.isfinite(total) or total <= 0:
    print(f"{description}: increase={total:g}", file=sys.stderr)
    sys.exit(1)
print(f"{total:g}")
PY
)"; then
    rm -f "$output"
    fail "expected signal did not move: $description (query: $query)"
  fi
  rm -f "$output"
  info "verified $description: increase=$value"
}

# lab_probe_targets runs the entire ping + TCP/80 probe loop in one bash
# process inside the namespace (one ip netns exec invocation in total). Each
# target gets one ping and one bash /dev/tcp attempt with a 1 second timeout;
# pairs are spaced by 0.04 seconds, so the maximum is 50 packets per second.
# The loop stops when the duration expires.
lab_probe_targets() {
  local namespace="$1" duration="$2"
  shift 2
  local targets=("$@")
  if [[ -z "$namespace" ]]; then
    fail "lab_probe_targets needs a namespace"
  fi
  if [[ ! "$duration" =~ ^[0-9]+$ ]] || (( duration <= 0 )); then
    fail "lab_probe_targets duration must be a positive integer"
  fi
  if (( ${#targets[@]} == 0 )); then
    fail "lab_probe_targets needs at least one target"
  fi
  local probe_script='duration="$1"; shift; deadline=$(( $(date -u +%s) + duration )); while (( $(date -u +%s) < deadline )); do for target in "$@"; do if (( $(date -u +%s) >= deadline )); then break 2; fi; ping -c 1 -W 1 "$target" >/dev/null 2>&1 & timeout 1 bash -c "exec 3<>/dev/tcp/$target/80" >/dev/null 2>&1 & sleep 0.04; done; done; wait || true'
  lab_as_root ip netns exec "$namespace" bash -c "$probe_script" lab-probe "$duration" "${targets[@]}"
}

lab_confirm_yes() {
  local prompt="$1" confirmation
  printf '%s' "$prompt"
  if ! read -r confirmation; then
    fail "confirmation not given"
  fi
  if [[ "$confirmation" != "yes" ]]; then
    fail "confirmation was not yes"
  fi
}
