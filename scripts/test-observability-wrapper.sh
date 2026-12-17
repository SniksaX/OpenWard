#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

mkdir "$temporary/bin"
cat >"$temporary/bin/docker" <<'FAKE'
#!/usr/bin/env bash
printf '%s\n' "$*" >>"${FAKE_DOCKER_LOG:?}"
exit 0
FAKE
chmod +x "$temporary/bin/docker"

cat >"$temporary/bin/ip" <<'FAKE'
#!/usr/bin/env bash
if [[ "$*" == *"addr"* ]]; then
  printf '2: wg0    inet 10.200.200.20/24 scope global wg0\n'
fi
exit 0
FAKE
chmod +x "$temporary/bin/ip"

fake_log="$temporary/docker.args"
env_file="$temporary/observability.env"
cat >"$env_file" <<EOF
OBS_VPN_BIND=127.0.0.2
SECRET_SENTINEL=super-secret-value
SHOULD_NOT_SOURCE=\$(touch "$temporary/sourced-marker")
EOF

status=0
run_wrapper() {
  local bind_mode="$1"
  local bind_value="$2"
  local envfile="$3"
  shift 3
  : >"$fake_log"
  local -a env_args=(env "PATH=$temporary/bin:$PATH" "FAKE_DOCKER_LOG=$fake_log" "OBS_ENV_FILE=$envfile")
  if [[ "$bind_mode" == "set" ]]; then
    env_args+=("OBS_VPN_BIND=$bind_value")
  fi
  set +e
  "${env_args[@]}" bash "$root/scripts/observability.sh" "$@" >"$temporary/out" 2>"$temporary/err"
  status=$?
  set -e
}

expected_compose="compose -p openward-observability -f $root/docker-compose.observability.yml"
expected_vpn_compose="compose -p openward-observability -f $root/docker-compose.observability.yml -f $root/docker-compose.observability.vpn.yml"

run_wrapper set 127.0.0.2 "$env_file" up
[[ "$status" == "0" ]] || fail "valid binding from env file failed: $(cat "$temporary/err")"
grep -qF -- "$expected_vpn_compose --env-file $env_file up -d" "$fake_log" \
  || fail "unexpected compose arguments: $(cat "$fake_log")"
[[ ! -e "$temporary/sourced-marker" ]] || fail "the wrapper sourced the env file"
if grep -qF "super-secret-value" "$temporary/out" "$temporary/err"; then
  fail "the wrapper printed a secret-like env value"
fi

run_wrapper unset "" "$temporary/missing.env" ps
[[ "$status" == "0" ]] || fail "default binding failed: $(cat "$temporary/err")"
if grep -qF -- "--env-file" "$fake_log"; then
  fail "the wrapper passed --env-file for a missing env file"
fi
grep -qF -- "$expected_compose ps" "$fake_log" || fail "unexpected default compose arguments: $(cat "$fake_log")"

for bind in 127.0.0.1 127.0.0.2 10.200.200.1 10.200.200.20; do
  run_wrapper set "$bind" "$temporary/missing.env" ps
  [[ "$status" == "0" ]] || fail "accepted binding $bind was rejected"
done

for bind in 0.0.0.0 "" "::" 10.200.200.2 10.200.200.21 192.168.1.5 example.com; do
  run_wrapper set "$bind" "$temporary/missing.env" ps
  [[ "$status" != "0" ]] || fail "invalid binding '$bind' was accepted"
  grep -q "OBS_VPN_BIND" "$temporary/err" || fail "missing OBS_VPN_BIND message for '$bind'"
  [[ ! -s "$fake_log" ]] || fail "docker was called for invalid binding '$bind'"
done

run_wrapper unset "" "$temporary/missing.env" logs --tail=5
[[ "$status" == "0" ]] || fail "logs subcommand failed"
grep -qF -- "$expected_compose logs --tail=5" "$fake_log" || fail "logs arguments were not passed through"

echo "observability-wrapper tests passed"
