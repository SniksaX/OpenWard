#!/usr/bin/env bash
set -euo pipefail

# Runtime smoke test for the observability stack. It uses a separate Compose
# project, dummy secrets and a temp Alertmanager config, and refuses to start if
# any stack port is already listening, so it cannot disturb a real stack.
#
# The CI runner kernel will not reproduce the target host failure where
# no-new-privileges broke container exec (Docker 29.10.0, kernel
# 7.0.0-31-generic), so this test proves config, uids, mounts and listeners,
# not that host-specific behaviour.

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

compose_file="$root/docker-compose.observability.yml"
project="openward-obs-smoke"
temporary="$(mktemp -d)"
chmod 0755 "$temporary"

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

dump_logs() {
  docker compose -p "$project" -f "$compose_file" logs --tail=30 prometheus alertmanager grafana >&2 2>/dev/null || true
}

cleanup() {
  docker compose -p "$project" -f "$compose_file" down -v >/dev/null 2>&1 || true
  rm -rf "$temporary"
}
trap cleanup EXIT

require() {
  command -v "$1" >/dev/null 2>&1 || fail "$1 is required"
}

require docker
require curl
require envsubst
require ss
require python3

if OBS_VPN_BIND=0.0.0.0 OBS_ENV_FILE="$temporary/missing.env" \
  "$root/scripts/observability.sh" ps >"$temporary/wrapper.out" 2>"$temporary/wrapper.err"; then
  fail "the observability wrapper accepted OBS_VPN_BIND=0.0.0.0"
fi
grep -q "OBS_VPN_BIND" "$temporary/wrapper.err" || fail "wrapper refusal message missing OBS_VPN_BIND"

for port in 3000 9090 9093 9094; do
  if ss -ltn 2>/dev/null | grep -E "[:.]$port([[:space:]]|$)" >/dev/null; then
    echo "refusing to run: port $port is already listening; an existing stack may be running" >&2
    exit 2
  fi
done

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

RENDER_ALERTMANAGER_ENV="$temporary/alertmanager.env" \
RENDER_ALERTMANAGER_OUTPUT="$temporary/alertmanager.yml" \
  "$root/scripts/render-alertmanager.sh" >/dev/null
chmod 0644 "$temporary/alertmanager.yml"

export OBS_SECRETS_DIR="$temporary"
export ALERTMANAGER_CONFIG="$temporary/alertmanager.yml"

echo "starting smoke stack"
if ! docker compose -p "$project" -f "$compose_file" up -d; then
  dump_logs
  fail "docker compose up"
fi

deadline=$((SECONDS + 90))
prometheus_ready=0
alertmanager_ready=0
grafana_ready=0
while ((SECONDS < deadline)); do
  if curl -fsS --max-time 2 http://127.0.0.1:9090/-/ready >/dev/null 2>&1; then
    prometheus_ready=1
  fi
  if curl -fsS --max-time 2 http://127.0.0.1:9093/-/ready >/dev/null 2>&1; then
    alertmanager_ready=1
  fi
  if health="$(curl -fsS --max-time 2 http://127.0.0.1:3000/api/health 2>/dev/null)" \
    && printf '%s' "$health" | grep -Eq '"database"[[:space:]]*:[[:space:]]*"ok"'; then
    grafana_ready=1
  fi
  if ((prometheus_ready == 1 && alertmanager_ready == 1 && grafana_ready == 1)); then
    break
  fi
  sleep 1
done

problems=0
pass() {
  echo "PASS: $1"
}
check() {
  echo "FAIL: $1" >&2
  problems=1
}

running="$(docker compose -p "$project" -f "$compose_file" ps --status running --services 2>/dev/null || true)"
running_sorted="$(printf '%s\n' "$running" | sed '/^$/d' | sort)"
expected_services="$(printf '%s\n' alertmanager grafana prometheus)"
if [[ "$running_sorted" == "$expected_services" ]]; then
  pass "prometheus, alertmanager and grafana are running"
else
  check "running services are not exactly prometheus, alertmanager and grafana"
fi

for port in 3000 9090 9093; do
  if ss -ltn 2>/dev/null | grep -qE "127\.0\.0\.1:$port([[:space:]]|$)"; then
    pass "listener on 127.0.0.1:$port"
  else
    check "no listener on 127.0.0.1:$port"
  fi
done
if ss -ltn 2>/dev/null | grep -qE '[:.]9094([[:space:]]|$)'; then
  check "unexpected listener on port 9094"
else
  pass "no listener on port 9094"
fi
for port in 3000 9090 9093 9094; do
  bad="$(ss -ltn 2>/dev/null | grep -E "[:.]$port([[:space:]]|$)" | grep -vE '(127\.0\.0\.1|\[::1\]):'"$port" || true)"
  if [[ -n "$bad" ]]; then
    check "port $port listens outside loopback"
  else
    pass "port $port is loopback only"
  fi
done

if ((prometheus_ready == 1)); then
  pass "prometheus /-/ready"
else
  check "prometheus /-/ready"
fi
if ((alertmanager_ready == 1)); then
  pass "alertmanager /-/ready"
else
  check "alertmanager /-/ready"
fi
if ((grafana_ready == 1)); then
  pass "grafana database is ok"
else
  check "grafana /api/health database is not ok"
fi

expected_rules="$(cat observability/prometheus/rules/*.yml | grep -cE '^[[:space:]]*- alert:')"
if rules_json="$(curl -fsS --max-time 5 http://127.0.0.1:9090/api/v1/rules 2>/dev/null)"; then
  actual_rules="$(printf '%s' "$rules_json" | python3 -c 'import json, sys; data = json.load(sys.stdin); print(sum(1 for g in data["data"]["groups"] for r in g.get("rules", []) if r.get("type") == "alerting"))' 2>/dev/null || true)"
  if [[ "$actual_rules" == "$expected_rules" ]]; then
    pass "prometheus has $expected_rules alert rules"
  else
    check "prometheus reports ${actual_rules:-no} alert rules, want $expected_rules"
  fi
else
  check "prometheus rules API failed"
fi

grafana_auth() {
  local path="$1"
  { printf 'user = "admin:'; cat "$temporary/grafana_admin_password"; printf '"\n'; } \
    | curl -fsS -K - --max-time 5 "http://127.0.0.1:3000$path"
}

if datasources="$(grafana_auth /api/datasources 2>/dev/null)"; then
  datasource_count="$(printf '%s' "$datasources" | python3 -c 'import json, sys; data = json.load(sys.stdin); print(sum(1 for d in data if d.get("type") == "prometheus"))' 2>/dev/null || true)"
  if [[ "$datasource_count" == "1" ]]; then
    pass "grafana has one provisioned prometheus datasource"
  else
    check "grafana prometheus datasource count is ${datasource_count:-unknown}, want 1"
  fi
else
  check "grafana datasource API failed"
fi

dashboard=""
dashboard_status=""
dashboard_body=""
dashboard_body_file="$temporary/dashboard.json"
dashboard_deadline=$((SECONDS + 30))
while ((SECONDS < dashboard_deadline)); do
  dashboard_status="$(printf 'user = "admin:%s"\n' "$(cat "$temporary/grafana_admin_password")" \
    | curl -sS -K - --max-time 5 -o "$dashboard_body_file" -w '%{http_code}' \
      http://127.0.0.1:3000/api/dashboards/uid/openward 2>/dev/null || true)"
  if [[ "$dashboard_status" == "200" ]]; then
    dashboard="$(cat "$dashboard_body_file")"
    break
  fi
  sleep 1
done
if [[ "$dashboard_status" == "200" ]]; then
  dashboard_uid="$(printf '%s' "$dashboard" | python3 -c 'import json, sys; print(json.load(sys.stdin)["dashboard"]["uid"])' 2>/dev/null || true)"
  if [[ "$dashboard_uid" == "openward" ]]; then
    pass "grafana OpenWard dashboard is provisioned"
  else
    check "grafana OpenWard dashboard UID is ${dashboard_uid:-missing}"
  fi
else
  dashboard_body="$(cat "$dashboard_body_file" 2>/dev/null || true)"
  check "grafana dashboard API failed: HTTP ${dashboard_status:-000}: ${dashboard_body}"
fi

if ((problems != 0)); then
  dump_logs
  fail "observability smoke test"
fi

echo "observability smoke test passed"
