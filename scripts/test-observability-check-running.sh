#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
script="$root/scripts/observability-init.sh"
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

mkdir "$temporary/bin"
cat >"$temporary/bin/docker" <<'FAKE'
#!/usr/bin/env bash
if [[ "$*" == *"ps --status running --services"* ]]; then
  printf '%s\n' prometheus alertmanager grafana
fi
exit 0
FAKE
cat >"$temporary/bin/curl" <<'FAKE'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"${FAKE_CURL_LOG:?}"
if [[ -n "${FAKE_CURL_FAIL:-}" && "$*" == *"$FAKE_CURL_FAIL"* ]]; then
  exit 22
fi
case "$*" in
  *"/api/health"*) printf '{"database":"ok"}\n' ;;
  *"/api/v1/query"*) printf '{"status":"success","data":{"result":[{"value":[1,"1"]}]}}\n' ;;
esac
exit 0
FAKE
cat >"$temporary/bin/ss" <<'FAKE'
#!/usr/bin/env bash
cat "${FAKE_SS_FILE:?}"
FAKE
chmod +x "$temporary/bin"/*
curl_log="$temporary/curl.log"
status=0
rendered_prometheus="$temporary/rendered-prometheus.yml"
printf 'dummy-rendered-prometheus-config\n' >"$rendered_prometheus"
chmod 644 "$rendered_prometheus"

make_ss() {
  local path="$1"
  shift
  : >"$path"
  local spec address port
  for spec in "$@"; do
    address="${spec%:*}"
    port="${spec##*:}"
    printf 'LISTEN 0 4096 %s:%s 0.0.0.0:*\n' "$address" "$port" >>"$path"
  done
}

run_check() {
  local bind_mode="$1"
  local bind_value="$2"
  local ss_file="$3"
  local curl_fail="${4:-}"
  : >"$curl_log"
  local -a envs=(
    env "PATH=$temporary/bin:$PATH" "FAKE_SS_FILE=$ss_file" "FAKE_CURL_LOG=$curl_log"
    "OBS_ENV_FILE=$temporary/missing.env" "OBS_SKIP_CHOWN=1"
    "OBS_RENDERED_PROMETHEUS_CONFIG=$rendered_prometheus"
  )
  if [[ "$bind_mode" == "set" ]]; then
    envs+=("OBS_VPN_BIND=$bind_value")
  fi
  if [[ -n "$curl_fail" ]]; then
    envs+=("FAKE_CURL_FAIL=$curl_fail")
  fi
  set +e
  "${envs[@]}" bash "$script" --check-running >"$temporary/out" 2>"$temporary/err"
  status=$?
  set -e
}

make_ss "$temporary/loopback.ss" "127.0.0.1:3000" "127.0.0.1:9090" "127.0.0.1:9093"
run_check unset "" "$temporary/loopback.ss"
[[ "$status" == "0" ]] || fail "loopback mode failed: $(cat "$temporary/out" "$temporary/err")"
grep -q "listener on 127.0.0.1:3000" "$temporary/out" || fail "loopback Grafana listener missing"
grep -qF "http://127.0.0.1:3000/api/health" "$curl_log" || fail "loopback Grafana health not queried"

make_ss "$temporary/vpn.ss" "127.0.0.1:9090" "127.0.0.1:9093" "10.200.200.1:9090" "10.200.200.1:9093" "10.200.200.1:3000"
run_check set 10.200.200.1 "$temporary/vpn.ss"
[[ "$status" == "0" ]] || fail "VPN mode failed: $(cat "$temporary/out" "$temporary/err")"
grep -q "listener on 10.200.200.1:3000" "$temporary/out" || fail "VPN Grafana listener missing"
grep -q "listener on 10.200.200.1:9090" "$temporary/out" || fail "VPN Prometheus listener missing"
grep -q "listener on 10.200.200.1:9093" "$temporary/out" || fail "VPN Alertmanager listener missing"
grep -qF "http://10.200.200.1:9090/-/ready" "$curl_log" || fail "VPN Prometheus readiness not queried"
grep -qF "http://127.0.0.1:9090/-/ready" "$curl_log" || fail "loopback Prometheus readiness not queried"
grep -qF "http://10.200.200.1:3000/api/health" "$curl_log" || fail "VPN Grafana health not queried"

make_ss "$temporary/wrong.ss" "127.0.0.1:9090" "127.0.0.1:9093" "10.200.200.1:9090" "10.200.200.1:9093" "127.0.0.1:3000"
run_check set 10.200.200.1 "$temporary/wrong.ss"
[[ "$status" != "0" ]] || fail "VPN mode accepted Grafana on the wrong address"
grep -q "no listener on 10.200.200.1:3000" "$temporary/out" "$temporary/err" || fail "wrong address failure missing"

make_ss "$temporary/vpn-wildcard.ss" "127.0.0.1:9090" "127.0.0.1:9093" "10.200.200.1:9090" "10.200.200.1:9093" "0.0.0.0:3000"
run_check set 10.200.200.1 "$temporary/vpn-wildcard.ss"
[[ "$status" != "0" ]] || fail "VPN mode accepted a wildcard Grafana listener"
grep -q "wildcard listener on port 3000" "$temporary/out" "$temporary/err" || fail "wildcard failure missing"

make_ss "$temporary/wildcard.ss" "0.0.0.0:9090" "127.0.0.1:3000" "127.0.0.1:9093"
run_check unset "" "$temporary/wildcard.ss"
[[ "$status" != "0" ]] || fail "loopback mode accepted a wildcard Prometheus listener"
grep -q "wildcard listener on port 9090" "$temporary/out" "$temporary/err" || fail "loopback wildcard failure missing"

make_ss "$temporary/cluster.ss" "127.0.0.1:3000" "127.0.0.1:9090" "127.0.0.1:9093" "127.0.0.1:9094"
run_check unset "" "$temporary/cluster.ss"
[[ "$status" != "0" ]] || fail "9094 listener was accepted"
grep -q "unexpected listener on port 9094" "$temporary/out" "$temporary/err" || fail "9094 failure missing"

make_ss "$temporary/vpn.ss" "127.0.0.1:9090" "127.0.0.1:9093" "10.200.200.1:9090" "10.200.200.1:9093" "10.200.200.1:3000"
run_check set 10.200.200.1 "$temporary/vpn.ss" "http://10.200.200.1:9090/-/ready"
[[ "$status" != "0" ]] || fail "VPN mode ignored a failed VPN Prometheus readiness"
grep -q "prometheus /-/ready on the VPN bind" "$temporary/out" "$temporary/err" || fail "VPN readiness failure missing"

run_check set 0.0.0.0 "$temporary/vpn.ss"
[[ "$status" != "0" ]] || fail "invalid OBS_VPN_BIND was accepted"
grep -q "OBS_VPN_BIND must be" "$temporary/err" || fail "JSON invalid-bind message missing"
[[ ! -s "$curl_log" ]] || fail "curl was used with an invalid OBS_VPN_BIND"

make_ss "$temporary/loopback.ss" "127.0.0.1:3000" "127.0.0.1:9090" "127.0.0.1:9093"
set +e
env "PATH=$temporary/bin:$PATH" "FAKE_SS_FILE=$temporary/loopback.ss" "FAKE_CURL_LOG=$curl_log" \
  "OBS_ENV_FILE=$temporary/missing.env" "OBS_SKIP_CHOWN=1" \
  "OBS_RENDERED_PROMETHEUS_CONFIG=$temporary/missing-prometheus.yml" \
  bash "$script" --check-running >"$temporary/out" 2>"$temporary/err"
status=$?
set -e
[[ "$status" != "0" ]] || fail "check-running accepted a missing rendered Prometheus config while Prometheus is running"
grep -q "Prometheus is running" "$temporary/out" "$temporary/err" || fail "missing rendered Prometheus problem missing from check-running"
grep -q "render-prometheus.sh" "$temporary/out" "$temporary/err" || fail "missing rendered Prometheus renderer hint missing from check-running"

echo "observability-check-running tests passed"
