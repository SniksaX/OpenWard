#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
env_file="${RENDER_ALERTMANAGER_ENV:-$root/observability/.env.observability}"
template="$root/observability/alertmanager/alertmanager.yml.tmpl"
output="${RENDER_ALERTMANAGER_OUTPUT:-$root/observability/alertmanager/alertmanager.yml}"

if ! command -v envsubst >/dev/null 2>&1; then
  echo "envsubst is required (install gettext)" >&2
  exit 1
fi
if [[ ! -f "$env_file" ]]; then
  echo "missing $env_file; copy observability/.env.observability.example and fill it" >&2
  exit 1
fi
if [[ ! -f "$template" ]]; then
  echo "missing $template" >&2
  exit 1
fi

# shellcheck disable=SC1090,SC1091
set -a
source "$env_file"
set +a

for name in SMTP_HOST_PORT SMTP_FROM SMTP_USER ALERT_TO; do
  if [[ -z "${!name:-}" ]]; then
    echo "$name must be set in $env_file" >&2
    exit 1
  fi
done

umask 077
temporary="$(mktemp "${output}.XXXXXX")"
trap 'rm -f "$temporary"' EXIT
envsubst '${SMTP_HOST_PORT} ${SMTP_FROM} ${SMTP_USER} ${ALERT_TO}' < "$template" > "$temporary"
mv "$temporary" "$output"
trap - EXIT
# The rendered file holds no secret: the SMTP password is read from a separate
# file. The container user must be able to read this file, so make it
# world-readable instead of keeping the umask's 0600.
chmod 0644 "$output"
echo "rendered $output"
