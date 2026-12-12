#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
compose_file="$root/docker-compose.observability.yml"
env_file="${OBS_ENV_FILE:-$root/observability/.env.observability}"

# shellcheck source=lib/observability-bind.sh
source "$root/scripts/lib/observability-bind.sh"

usage() {
  echo "usage: $0 {up|down|stop|restart|ps|logs} [args...]" >&2
  exit 2
}

if [[ $# -eq 0 ]]; then
  usage
fi
command="$1"
shift
case "$command" in
  up | down | stop | restart | ps | logs) ;;
  *) usage ;;
esac

# GRAFANA_BIND: shell environment wins, then the env file, then the default.
if [[ ${GRAFANA_BIND+x} ]]; then
  bind="$GRAFANA_BIND"
elif [[ -f "$env_file" ]] && grep -qE '^[[:space:]]*GRAFANA_BIND[[:space:]]*=' "$env_file"; then
  bind="$(sed -n 's/^[[:space:]]*GRAFANA_BIND[[:space:]]*=[[:space:]]*//p' "$env_file" | tail -1)"
  bind="${bind%$'\r'}"
  bind="$(printf '%s' "$bind" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//; s/^"//; s/"$//')"
else
  bind="127.0.0.1"
fi

if ! valid_grafana_bind "$bind"; then
  echo "refusing to run: $(grafana_bind_message)" >&2
  exit 2
fi

compose_args=(-p openward-observability -f "$compose_file")
if [[ -f "$env_file" ]]; then
  compose_args+=(--env-file "$env_file")
fi

if [[ "$command" == "up" && $# -eq 0 ]]; then
  set -- -d
fi

exec docker compose "${compose_args[@]}" "$command" "$@"
