#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

prometheus_image="${PROMETHEUS_IMAGE:-prom/prometheus:v3.5.0}"
alertmanager_image="${ALERTMANAGER_IMAGE:-prom/alertmanager:v0.28.1}"

if ! command -v docker >/dev/null 2>&1; then
  echo "docker is required" >&2
  exit 1
fi
if ! command -v envsubst >/dev/null 2>&1; then
  echo "envsubst is required (install gettext)" >&2
  exit 1
fi

echo "testing observability init"
"$root/scripts/test-observability-init.sh"

echo "checking prometheus config"
docker run --rm --network none \
  --entrypoint promtool \
  -v "$root/observability/prometheus:/etc/prometheus:ro" \
  "$prometheus_image" check config /etc/prometheus/prometheus.yml

echo "checking prometheus rules"
docker run --rm --network none \
  --entrypoint promtool \
  -v "$root/observability/prometheus:/etc/prometheus:ro" \
  "$prometheus_image" check rules /etc/prometheus/rules/openward.rules.yml

echo "testing prometheus rules"
docker run --rm --network none \
  --entrypoint promtool \
  -v "$root/observability/prometheus:/etc/prometheus:ro" \
  "$prometheus_image" test rules /etc/prometheus/tests/openward.rules.test.yml

echo "checking alertmanager config"
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT
SMTP_HOST_PORT="smtp.example.invalid:587" \
SMTP_FROM="openward@example.invalid" \
SMTP_USER="smtp-user" \
ALERT_TO="alerts@example.invalid" \
envsubst '${SMTP_HOST_PORT} ${SMTP_FROM} ${SMTP_USER} ${ALERT_TO}' \
  < observability/alertmanager/alertmanager.yml.tmpl \
  > "$temporary/alertmanager.yml"
docker run --rm --network none \
  --entrypoint amtool \
  -v "$temporary:/etc/alertmanager:ro" \
  "$alertmanager_image" check-config /etc/alertmanager/alertmanager.yml

echo "checking compose config"
docker compose -f docker-compose.observability.yml config >/dev/null

echo "observability checks passed"
