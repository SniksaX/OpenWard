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

run_init() {
  local secrets_dir="$1"
  local input="$2"
  local out="$3"
  local err="$4"
  printf '%s\n' "$input" | OBS_SKIP_CHOWN=1 OBS_SECRETS_DIR="$secrets_dir" bash "$script" >"$out" 2>"$err"
}

mkdir -p "$temporary/bin"
cat >"$temporary/bin/ip" <<'FAKE'
#!/usr/bin/env bash
if [[ "$*" == *"addr"* ]]; then
  printf '2: wg0    inet 10.200.200.20/24 scope global wg0\n'
fi
exit 0
FAKE
chmod +x "$temporary/bin/ip"
export PATH="$temporary/bin:$PATH"

secrets="$temporary/secrets"
run_init "$secrets" "test-smtp-password" "$temporary/out1" "$temporary/err1"
for name in metrics_token grafana_admin_password smtp_password; do
  [[ -f "$secrets/$name" ]] || fail "missing $name"
  [[ "$(stat -c '%a' "$secrets/$name")" == "400" ]] || fail "mode for $name is not 400"
  digest="$(sha256sum "$secrets/$name" | cut -d' ' -f1)"
  printf '%s  %s\n' "$digest" "$name" >>"$temporary/sums1"
done
[[ "$(stat -c '%a' "$secrets")" == "700" ]] || fail "secrets directory mode is not 700"

token_length="$(wc -c < "$secrets/metrics_token" | tr -d ' ')"
((token_length >= 32)) || fail "metrics_token is too short"
[[ ! -s "$secrets/smtp_password" ]] && fail "smtp_password is empty"

grep -qF "$(cat "$secrets/metrics_token")" "$temporary/out1" && fail "metrics token leaked to stdout"
grep -qF "$(cat "$secrets/metrics_token")" "$temporary/err1" && fail "metrics token leaked to stderr"
grep -qF "test-smtp-password" "$temporary/out1" && fail "SMTP password leaked to stdout"
grep -qF "test-smtp-password" "$temporary/err1" && fail "SMTP password leaked to stderr"

run_init "$secrets" "different-input" "$temporary/out2" "$temporary/err2"
for name in metrics_token grafana_admin_password smtp_password; do
  digest="$(sha256sum "$secrets/$name" | cut -d' ' -f1)"
  printf '%s  %s\n' "$digest" "$name" >>"$temporary/sums2"
done
cmp -s "$temporary/sums1" "$temporary/sums2" || fail "second run changed existing secrets"

empty_dir="$temporary/empty"
if run_init "$empty_dir" "" "$temporary/out3" "$temporary/err3"; then
  fail "empty SMTP password was accepted"
fi
[[ -f "$empty_dir/smtp_password" ]] && fail "empty SMTP password created a file"
grep -qi "must not be empty" "$temporary/err3" || fail "empty password error message missing"
grep -q "test-smtp-password" "$temporary/err3" && fail "SMTP password leaked to stderr on refusal"

rendered="$temporary/rendered-alertmanager.yml"
printf 'dummy-rendered-config\n' >"$rendered"
chmod 644 "$rendered"
rendered_prometheus="$temporary/rendered-prometheus.yml"
printf 'dummy-rendered-prometheus-config\n' >"$rendered_prometheus"
chmod 644 "$rendered_prometheus"
OBS_SKIP_CHOWN=1 OBS_SECRETS_DIR="$secrets" OBS_RENDERED_CONFIG="$rendered" OBS_RENDERED_PROMETHEUS_CONFIG="$rendered_prometheus" bash "$script" --check >"$temporary/check_out" 2>&1 || fail "check mode failed: $(cat "$temporary/check_out")"
grep -q "^OK" "$temporary/check_out" || fail "check mode did not print OK"
grep -q "does not verify that the stack is running" "$temporary/check_out" || fail "check OK wording does not say it does not verify the running stack"

chmod 600 "$rendered"
if OBS_SKIP_CHOWN=1 OBS_SECRETS_DIR="$secrets" OBS_RENDERED_CONFIG="$rendered" OBS_RENDERED_PROMETHEUS_CONFIG="$rendered_prometheus" bash "$script" --check >"$temporary/check_bad" 2>&1; then
  fail "check mode accepted a rendered config that the container user cannot read"
fi
grep -qi "world-readable" "$temporary/check_bad" || fail "unreadable rendered config error message missing"
chmod 644 "$rendered"

check_bind() {
  local bind="$1"
  OBS_VPN_BIND="$bind" OBS_SKIP_CHOWN=1 OBS_SECRETS_DIR="$secrets" OBS_RENDERED_CONFIG="$rendered" OBS_RENDERED_PROMETHEUS_CONFIG="$rendered_prometheus" bash "$script" --check
}

for bind in 127.0.0.1 127.0.0.2 10.200.200.1 10.200.200.20; do
  if ! check_bind "$bind" >"$temporary/bind_ok" 2>&1; then
    fail "check mode rejected accepted OBS_VPN_BIND=$bind: $(cat "$temporary/bind_ok")"
  fi
done

for bind in "" 0.0.0.0 "::" 10.200.200.2 10.200.200.21 192.168.1.5 example.com; do
  if check_bind "$bind" >"$temporary/bind_bad" 2>&1; then
    fail "check mode accepted invalid OBS_VPN_BIND=$bind"
  fi
  grep -q "OBS_VPN_BIND" "$temporary/bind_bad" || fail "missing OBS_VPN_BIND message for $bind"
done

mkdir -p "$temporary/dockerbin"
cat >"$temporary/dockerbin/docker" <<'FAKE'
#!/usr/bin/env bash
if [[ "$*" == *"ps --status running --services"* ]]; then
  printf 'prometheus\n'
fi
exit 0
FAKE
chmod +x "$temporary/dockerbin/docker"
if PATH="$temporary/dockerbin:$PATH" OBS_SKIP_CHOWN=1 OBS_SECRETS_DIR="$secrets" OBS_RENDERED_CONFIG="$rendered" OBS_RENDERED_PROMETHEUS_CONFIG="$temporary/missing-prometheus.yml" bash "$script" --check >"$temporary/missing_prom" 2>&1; then
  fail "check accepted a missing rendered Prometheus config while Prometheus is running"
fi
grep -q "Prometheus is running" "$temporary/missing_prom" || fail "missing rendered Prometheus file problem is not clear"
grep -q "render-prometheus.sh" "$temporary/missing_prom" || fail "missing rendered Prometheus file message does not name the renderer"

echo "observability-init tests passed"
