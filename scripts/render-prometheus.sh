#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
env_file="${RENDER_PROMETHEUS_ENV:-$root/observability/.env.observability}"
template="$root/observability/prometheus/prometheus.yml.tmpl"
output="${RENDER_PROMETHEUS_OUTPUT:-$root/observability/prometheus/prometheus.yml}"

if ! command -v envsubst >/dev/null 2>&1; then
  echo "envsubst is required (install gettext)" >&2
  exit 1
fi
if [[ ! -f "$template" ]]; then
  echo "missing $template" >&2
  exit 1
fi

if [[ -f "$env_file" ]]; then
  # shellcheck disable=SC1090,SC1091
  set -a
  source "$env_file"
  set +a
fi

target="${OPENWARD_METRICS_TARGET:-127.0.0.1:4444}"
if [[ ! "$target" =~ ^([A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?):([0-9]{1,5})$ ]]; then
  echo "OPENWARD_METRICS_TARGET must be host:port (for example 10.200.200.1:4444), got '$target'" >&2
  exit 1
fi
port="${BASH_REMATCH[3]}"
if ((10#$port < 1 || 10#$port > 65535)); then
  echo "OPENWARD_METRICS_TARGET port must be between 1 and 65535, got '$target'" >&2
  exit 1
fi
export OPENWARD_METRICS_TARGET="$target"

umask 077
temporary="$(mktemp "${output}.XXXXXX")"
trap 'rm -f "$temporary"' EXIT
envsubst '${OPENWARD_METRICS_TARGET}' < "$template" > "$temporary"
mv "$temporary" "$output"
trap - EXIT
# The rendered file holds no secret; the Prometheus container user (65534)
# must be able to read it, so make it world-readable instead of 0600.
chmod 0644 "$output"
echo "rendered $output"
