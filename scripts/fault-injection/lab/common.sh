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
    *) return 1 ;;
  esac
}

lab_validate_peer_name() {
  lab_peer_index "$1" >/dev/null || fail "unknown lab peer '$1' (expected lab-admin or lab-guest)"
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

# lab_guest_rule reads the guest_to_all rule from firewall.go and prints its
# source range and destination on two lines. This keeps the lab target list
# tied to the real DROP rule instead of a duplicated constant.
lab_guest_rule() {
  python3 - "$LAB_REPO_ROOT/backend/src/firewall/firewall.go" <<'PY'
import re
import sys

path = sys.argv[1]
line = ""
with open(path, encoding="utf-8") as handle:
    for line in handle:
        if 'ID: "guest_to_all"' in line:
            break
    else:
        print("guest_to_all rule not found", file=sys.stderr)
        sys.exit(1)
source = re.search(r'Source:\s*"([^"]+)"', line)
destination = re.search(r'Destination:\s*"([^"]+)"', line)
if not source or not destination:
    print("guest_to_all rule is missing Source or Destination", file=sys.stderr)
    sys.exit(1)
print(source.group(1))
print(destination.group(1))
PY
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
