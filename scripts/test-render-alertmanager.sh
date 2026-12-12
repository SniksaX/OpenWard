#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT

fail() {
  echo "FAIL: $*" >&2
  exit 1
}

env_file="$temporary/alertmanager.env"
output="$temporary/alertmanager.yml"
printf '%s\n' \
  'SMTP_HOST_PORT=smtp.example.invalid:587' \
  'SMTP_FROM=openward@example.invalid' \
  'SMTP_USER=smtp-user' \
  'ALERT_TO=alerts@example.invalid' \
  'SMTP_PASSWORD=sentinel-smtp-password' >"$env_file"

RENDER_ALERTMANAGER_ENV="$env_file" \
RENDER_ALERTMANAGER_OUTPUT="$output" \
  "$root/scripts/render-alertmanager.sh" >/dev/null

[[ -f "$output" ]] || fail "rendered file missing"
mode="$(stat -c '%a' "$output")"
[[ "$mode" == "644" ]] || fail "rendered file mode is $mode, want 644"

if grep -qF '${' "$output"; then
  fail "unsubstituted placeholder left in the rendered file"
fi
for value in 'smtp.example.invalid:587' 'openward@example.invalid' 'smtp-user' 'alerts@example.invalid'; do
  grep -qF "$value" "$output" || fail "missing rendered value: $value"
done
grep -qF "smtp_auth_password_file: '/etc/alertmanager/secrets/smtp_password'" "$output" \
  || fail "smtp_auth_password_file line missing"
if grep -qF 'sentinel-smtp-password' "$output"; then
  fail "SMTP password value leaked into the rendered file"
fi

echo "render-alertmanager tests passed"
