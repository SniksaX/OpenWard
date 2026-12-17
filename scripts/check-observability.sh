#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

prometheus_image="${PROMETHEUS_IMAGE:-prom/prometheus:v3.5.0}"
alertmanager_image="${ALERTMANAGER_IMAGE:-prom/alertmanager:v0.28.1}"

require() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "error: $1 is required" >&2
    exit 1
  }
}

run_step() {
  local name="$1"
  shift
  echo "checking $name"
  if ! "$@"; then
    echo "error: $name failed" >&2
    exit 1
  fi
}

require docker
require envsubst

temporary="$(mktemp -d)"
cleanup() {
  rm -rf "$temporary"
}
trap cleanup EXIT
# The containers run as non-root, so the mount sources must be traversable and
# readable by them even though real secrets are more restrictive.
chmod 0755 "$temporary"

printf 'dummy-metrics-token-not-a-real-secret' >"$temporary/metrics_token"
printf 'dummy-smtp-password-not-a-real-secret' >"$temporary/smtp_password"
printf 'dummy-grafana-admin-password-not-a-real-secret' >"$temporary/grafana_admin_password"
printf '%s\n' \
  'SMTP_HOST_PORT=smtp.example.invalid:587' \
  'SMTP_FROM=openward@example.invalid' \
  'SMTP_USER=smtp-user' \
  'ALERT_TO=alerts@example.invalid' >"$temporary/alertmanager.env"
chmod 0644 \
  "$temporary/metrics_token" \
  "$temporary/smtp_password" \
  "$temporary/grafana_admin_password" \
  "$temporary/alertmanager.env"

run_step "observability init tests" bash "$root/scripts/test-observability-init.sh"

run_step "alertmanager render tests" bash "$root/scripts/test-render-alertmanager.sh"

run_step "prometheus render tests" bash "$root/scripts/test-render-prometheus.sh"

run_step "observability wrapper tests" bash "$root/scripts/test-observability-wrapper.sh"

run_step "observability running checks tests" bash "$root/scripts/test-observability-check-running.sh"

run_step "prometheus render" env \
  RENDER_PROMETHEUS_ENV="$temporary/missing.env" \
  RENDER_PROMETHEUS_OUTPUT="$temporary/prometheus.yml" \
  "$root/scripts/render-prometheus.sh"
chmod 0644 "$temporary/prometheus.yml"

run_step "prometheus config" docker run --rm --network none \
  --entrypoint promtool \
  -v "$temporary/prometheus.yml:/etc/prometheus/prometheus.yml:ro" \
  -v "$root/observability/prometheus/rules:/etc/prometheus/rules:ro" \
  -v "$temporary/metrics_token:/etc/prometheus/secrets/metrics_token:ro" \
  "$prometheus_image" check config /etc/prometheus/prometheus.yml

run_step "prometheus rules" docker run --rm --network none \
  --entrypoint promtool \
  -v "$root/observability/prometheus/rules:/etc/prometheus/rules:ro" \
  "$prometheus_image" check rules /etc/prometheus/rules/openward.rules.yml

run_step "prometheus rule tests" docker run --rm --network none \
  --entrypoint promtool \
  -v "$root/observability/prometheus/rules:/etc/prometheus/rules:ro" \
  -v "$root/observability/prometheus/tests:/etc/prometheus/tests:ro" \
  "$prometheus_image" test rules /etc/prometheus/tests/openward.rules.test.yml

run_step "alertmanager config" env \
  RENDER_ALERTMANAGER_ENV="$temporary/alertmanager.env" \
  RENDER_ALERTMANAGER_OUTPUT="$temporary/alertmanager.yml" \
  "$root/scripts/render-alertmanager.sh"
chmod 0644 "$temporary/alertmanager.yml"

run_step "alertmanager check-config" docker run --rm --network none \
  --entrypoint amtool \
  -v "$temporary/alertmanager.yml:/etc/alertmanager/alertmanager.yml:ro" \
  -v "$temporary/smtp_password:/etc/alertmanager/secrets/smtp_password:ro" \
  "$alertmanager_image" check-config /etc/alertmanager/alertmanager.yml

run_step "compose config (loopback)" env OBS_SECRETS_DIR="$temporary" \
  docker compose -f docker-compose.observability.yml config --quiet

run_step "compose config (VPN override)" env OBS_SECRETS_DIR="$temporary" OBS_VPN_BIND=10.200.200.1 \
  docker compose -f docker-compose.observability.yml -f docker-compose.observability.vpn.yml config --quiet

echo "observability checks passed"
