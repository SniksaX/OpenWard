#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=lib/observability-bind.sh
source "$root/scripts/lib/observability-bind.sh"
secrets_dir="${OBS_SECRETS_DIR:-$root/observability/secrets}"
case "$secrets_dir" in
  /*) ;;
  *) secrets_dir="$root/$secrets_dir" ;;
esac
rendered_config="${OBS_RENDERED_CONFIG:-$root/observability/alertmanager/alertmanager.yml}"
rendered_prometheus_config="${OBS_RENDERED_PROMETHEUS_CONFIG:-$root/observability/prometheus/prometheus.yml}"
env_file="${OBS_ENV_FILE:-$root/observability/.env.observability}"
skip_chown="${OBS_SKIP_CHOWN:-0}"
euid="$(id -u)"

usage() {
  echo "usage: $0 [--check|--check-running]" >&2
  exit 2
}

mode="init"
if [[ $# -gt 1 ]]; then
  usage
fi
case "${1:-}" in
  "") ;;
  --check) mode="check" ;;
  --check-running) mode="check-running" ;;
  *) usage ;;
esac

# OBS_VPN_BIND: shell environment wins, then the env file, then no VPN bind.
vpn_bind_set="false"
obs_vpn_bind=""
if [[ ${OBS_VPN_BIND+x} ]]; then
  obs_vpn_bind="$OBS_VPN_BIND"
  vpn_bind_set="true"
elif [[ -f "$env_file" ]] && grep -qE '^[[:space:]]*OBS_VPN_BIND[[:space:]]*=' "$env_file"; then
  obs_vpn_bind="$(sed -n 's/^[[:space:]]*OBS_VPN_BIND[[:space:]]*=[[:space:]]*//p' "$env_file" | tail -1)"
  obs_vpn_bind="${obs_vpn_bind%$'\r'}"
  obs_vpn_bind="$(printf '%s' "$obs_vpn_bind" | sed 's/^[[:space:]]*//; s/[[:space:]]*$//; s/^"//; s/"$//')"
  vpn_bind_set="true"
fi
vpn_mode="false"
if [[ "$vpn_bind_set" == "true" ]] && valid_obs_vpn_bind "$obs_vpn_bind"; then
  vpn_mode="true"
fi

require() {
  command -v "$1" >/dev/null 2>&1 || {
    echo "error: $1 is required" >&2
    exit 1
  }
}

owner_for() {
  case "$1" in
    metrics_token | smtp_password) printf '%s' 65534 ;;
    grafana_admin_password) printf '%s' 472 ;;
    *) return 1 ;;
  esac
}

needs_sudo() {
  [[ "$skip_chown" != "1" && "$euid" != "0" ]]
}

path_exists() {
  local path="$1"
  if [[ -f "$path" ]]; then
    return 0
  fi
  if needs_sudo; then
    sudo test -f "$path"
    return
  fi
  return 1
}

stat_field() {
  local path="$1"
  local field="$2"
  if [[ "$skip_chown" == "1" || "$euid" == "0" ]] || [[ -r "$path" ]]; then
    stat -c "%$field" "$path"
  else
    sudo stat -c "%$field" "$path"
  fi
}

listener_lines() {
  local port="$1"
  ss -ltn 2>/dev/null | grep -E "[:.]$port([[:space:]]|$)" || true
}

prometheus_container_running() {
  command -v docker >/dev/null 2>&1 || return 1
  docker compose -f "$root/docker-compose.observability.yml" ps --status running --services 2>/dev/null | grep -qx prometheus
}

umask 077

if [[ "$mode" == "check" ]]; then
  problems=0
  for name in metrics_token grafana_admin_password smtp_password; do
    path="$secrets_dir/$name"
    if ! path_exists "$path"; then
      echo "problem: missing $path" >&2
      problems=1
      continue
    fi
    mode_bits="$(stat_field "$path" a)"
    if [[ "$mode_bits" != "400" ]]; then
      echo "problem: $path mode is $mode_bits, want 400" >&2
      problems=1
    fi
    if [[ "$skip_chown" != "1" ]]; then
      uid="$(stat_field "$path" u)"
      want="$(owner_for "$name")"
      if [[ "$uid" != "$want" ]]; then
        echo "problem: $path owner is $uid, want $want" >&2
        problems=1
      fi
    fi
    if [[ "$(stat_field "$path" s)" == "0" ]]; then
      echo "problem: $path is empty" >&2
      problems=1
    fi
  done
  if path_exists "$secrets_dir/metrics_token"; then
    length="$(stat_field "$secrets_dir/metrics_token" s)"
    if ((length < 32)); then
      echo "problem: metrics_token is $length bytes, want at least 32" >&2
      problems=1
    fi
  fi

  if path_exists "$rendered_config"; then
    mode_bits="$(stat_field "$rendered_config" a)"
    if ((0$mode_bits & 004)); then
      :
    else
      echo "problem: $rendered_config mode is $mode_bits, not world-readable; the container user cannot read it. Re-run ./scripts/render-alertmanager.sh" >&2
      problems=1
    fi
  else
    echo "note: $rendered_config is not rendered yet; run ./scripts/render-alertmanager.sh before starting the stack" >&2
  fi

  if path_exists "$rendered_prometheus_config"; then
    mode_bits="$(stat_field "$rendered_prometheus_config" a)"
    if ((0$mode_bits & 004)); then
      :
    else
      echo "problem: $rendered_prometheus_config mode is $mode_bits, not world-readable; the container user cannot read it. Re-run ./scripts/render-prometheus.sh" >&2
      problems=1
    fi
  else
    if prometheus_container_running; then
      echo "problem: $rendered_prometheus_config is not rendered and Prometheus is running; its bind mount points to a missing file. Run ./scripts/render-prometheus.sh, then restart Prometheus manually." >&2
      problems=1
    else
      echo "note: $rendered_prometheus_config is not rendered yet; run ./scripts/render-prometheus.sh before starting the stack" >&2
    fi
  fi

  if [[ "$vpn_bind_set" == "true" ]] && ! valid_obs_vpn_bind "$obs_vpn_bind"; then
    echo "problem: $(obs_vpn_bind_message); got '$obs_vpn_bind'" >&2
    problems=1
  fi

  if command -v ss >/dev/null 2>&1; then
    for port in 9090 9093; do
      while IFS= read -r line; do
        [[ -z "$line" ]] && continue
        if [[ "$line" == *"127.0.0.1:$port"* || "$line" == *"[::1]:$port"* ]]; then
          continue
        fi
        if [[ "$vpn_mode" == "true" && "$line" == *"$obs_vpn_bind:$port"* ]]; then
          continue
        fi
        echo "problem: port $port listens on an unexpected address: $line" >&2
        problems=1
      done < <(listener_lines "$port")
    done
    while IFS= read -r line; do
      [[ -z "$line" ]] && continue
      if [[ "$line" == *"127.0.0.1:3000"* || "$line" == *"[::1]:3000"* ]]; then
        continue
      fi
      if [[ "$vpn_mode" == "true" && "$line" == *"$obs_vpn_bind:3000"* ]]; then
        continue
      fi
      echo "problem: port 3000 listens on an unexpected address: $line" >&2
      problems=1
    done < <(listener_lines 3000)
    while IFS= read -r line; do
      [[ -z "$line" ]] && continue
      echo "problem: unexpected listener on port 9094: $line" >&2
      problems=1
    done < <(listener_lines 9094)
  else
    echo "problem: ss is required for the listener check" >&2
    problems=1
  fi

  if ((problems != 0)); then
    exit 1
  fi
  echo "OK: pre-start checks passed; this does not verify that the stack is running. Use --check-running after starting the stack."
  exit 0
fi

if [[ "$mode" == "check-running" ]]; then
  require docker
  require curl
  require ss
  if [[ "$vpn_bind_set" == "true" ]] && ! valid_obs_vpn_bind "$obs_vpn_bind"; then
    echo "error: $(obs_vpn_bind_message); got '$obs_vpn_bind'" >&2
    exit 1
  fi
  problems=0
  pass() {
    echo "PASS: $1"
  }
  fail() {
    echo "FAIL: $1" >&2
    problems=1
  }
  warn() {
    echo "WARN: $1"
  }

  running="$(docker compose -f "$root/docker-compose.observability.yml" ps --status running --services 2>/dev/null || true)"
  if printf '%s\n' "$running" | grep -qx prometheus && ! path_exists "$rendered_prometheus_config"; then
    fail "Prometheus is running but $rendered_prometheus_config is missing; run ./scripts/render-prometheus.sh, then restart Prometheus manually"
  fi
  for service in prometheus alertmanager grafana; do
    if printf '%s\n' "$running" | grep -qx "$service"; then
      pass "service $service is running"
    else
      fail "service $service is not running"
    fi
  done
  running_sorted="$(printf '%s\n' "$running" | sed '/^$/d' | sort)"
  expected_services="$(printf '%s\n' alertmanager grafana prometheus)"
  if [[ "$running_sorted" == "$expected_services" ]]; then
    pass "exactly prometheus, alertmanager and grafana are running"
  else
    fail "running services are not exactly prometheus, alertmanager and grafana"
  fi

  wildcard_found=0
  for port in 3000 9090 9093 9094; do
    if listener_lines "$port" | grep -qE '(^|[[:space:]])(0\.0\.0\.0|\[::\]):'"$port"'([[:space:]]|$)'; then
      fail "wildcard listener on port $port"
      wildcard_found=1
    fi
  done
  if ((wildcard_found == 0)); then
    pass "no wildcard listeners on 3000, 9090, 9093 or 9094"
  fi
  if [[ -n "$(listener_lines 9094)" ]]; then
    fail "unexpected listener on port 9094"
  else
    pass "no listener on port 9094"
  fi

  if [[ "$vpn_mode" == "true" ]]; then
    for spec in "127.0.0.1:9090" "127.0.0.1:9093" "$obs_vpn_bind:9090" "$obs_vpn_bind:9093" "$obs_vpn_bind:3000"; do
      address="${spec%:*}"
      port="${spec##*:}"
      if listener_lines "$port" | grep -qF "$address:$port"; then
        pass "listener on $spec"
      else
        fail "no listener on $spec"
      fi
    done
    for port in 9090 9093; do
      bad="$(listener_lines "$port" | grep -vE '(127\.0\.0\.1|\[::1\]):'"$port" | grep -vF "$obs_vpn_bind:$port" || true)"
      if [[ -n "$bad" ]]; then
        fail "port $port listens on an unexpected address: $bad"
      else
        pass "port $port listens only on loopback and $obs_vpn_bind"
      fi
    done
    bad="$(listener_lines 3000 | grep -vE '(127\.0\.0\.1|\[::1\]):3000' | grep -vF "$obs_vpn_bind:3000" || true)"
    if [[ -n "$bad" ]]; then
      fail "port 3000 listens on an unexpected address: $bad"
    else
      pass "port 3000 listens only on the VPN bind"
    fi

    if curl -fsS --max-time 5 http://127.0.0.1:9090/-/ready >/dev/null 2>&1; then
      pass "prometheus /-/ready on loopback"
    else
      fail "prometheus /-/ready on loopback"
    fi
    if curl -fsS --max-time 5 "http://$obs_vpn_bind:9090/-/ready" >/dev/null 2>&1; then
      pass "prometheus /-/ready on the VPN bind"
    else
      fail "prometheus /-/ready on the VPN bind"
    fi
    if curl -fsS --max-time 5 http://127.0.0.1:9093/-/ready >/dev/null 2>&1; then
      pass "alertmanager /-/ready on loopback"
    else
      fail "alertmanager /-/ready on loopback"
    fi
    if curl -fsS --max-time 5 "http://$obs_vpn_bind:9093/-/ready" >/dev/null 2>&1; then
      pass "alertmanager /-/ready on the VPN bind"
    else
      fail "alertmanager /-/ready on the VPN bind"
    fi
    if health="$(curl -fsS --max-time 5 "http://$obs_vpn_bind:3000/api/health" 2>/dev/null)" \
      && printf '%s' "$health" | grep -Eq '"database"[[:space:]]*:[[:space:]]*"ok"'; then
      pass "grafana database is ok on the VPN bind"
    else
      fail "grafana /api/health database is not ok on the VPN bind"
    fi
  else
    if listener_lines 3000 | grep -qE "127\.0\.0\.1:3000([[:space:]]|$)"; then
      pass "listener on 127.0.0.1:3000"
    else
      fail "no listener on 127.0.0.1:3000"
    fi
    for port in 9090 9093; do
      if listener_lines "$port" | grep -qE "127\.0\.0\.1:$port([[:space:]]|$)"; then
        pass "listener on 127.0.0.1:$port"
      else
        fail "no listener on 127.0.0.1:$port"
      fi
      bad="$(listener_lines "$port" | grep -vE '(127\.0\.0\.1|\[::1\]):'"$port" || true)"
      if [[ -n "$bad" ]]; then
        fail "port $port listens outside loopback: $bad"
      else
        pass "port $port is loopback only"
      fi
    done
    bad="$(listener_lines 3000 | grep -vE '(127\.0\.0\.1|\[::1\]):3000' || true)"
    if [[ -n "$bad" ]]; then
      fail "port 3000 listens outside loopback: $bad"
    else
      pass "port 3000 is loopback only"
    fi

    if curl -fsS --max-time 5 http://127.0.0.1:9090/-/ready >/dev/null 2>&1; then
      pass "prometheus /-/ready"
    else
      fail "prometheus /-/ready"
    fi
    if curl -fsS --max-time 5 http://127.0.0.1:9093/-/ready >/dev/null 2>&1; then
      pass "alertmanager /-/ready"
    else
      fail "alertmanager /-/ready"
    fi
    if health="$(curl -fsS --max-time 5 http://127.0.0.1:3000/api/health 2>/dev/null)" \
      && printf '%s' "$health" | grep -Eq '"database"[[:space:]]*:[[:space:]]*"ok"'; then
      pass "grafana database is ok"
    else
      fail "grafana /api/health database is not ok"
    fi
  fi

  if query="$(curl -fsS --max-time 5 --get --data-urlencode 'query=up{job="openward"}' http://127.0.0.1:9090/api/v1/query 2>/dev/null)"; then
    if printf '%s' "$query" | grep -q '"status":"success"'; then
      value="$(printf '%s' "$query" | grep -oE '"value":\[[^]]*\]' | head -1 | sed 's/.*, *"//; s/".*//')"
      case "$value" in
        1) pass "prometheus up{job=\"openward\"} is 1" ;;
        0) warn "prometheus up{job=\"openward\"} is 0; OpenWard may be down" ;;
        *) fail "prometheus up{job=\"openward\"} returned an unexpected value" ;;
      esac
    else
      fail "prometheus up{job=\"openward\"} query did not succeed"
    fi
  else
    fail "prometheus up{job=\"openward\"} query errored"
  fi

  if ((problems != 0)); then
    exit 1
  fi
  echo "OK: the observability stack is running and reachable on the configured addresses."
  exit 0
fi

require openssl
if needs_sudo; then
  require sudo
fi

if [[ ! -d "$secrets_dir" ]]; then
  if [[ "$skip_chown" == "1" || "$euid" != "0" ]]; then
    mkdir -m 0700 "$secrets_dir"
  else
    install -d -m 0700 "$secrets_dir"
  fi
fi

write_secret() {
  local path="$1"
  if [[ "$skip_chown" == "1" || "$euid" == "0" ]]; then
    cat > "$path"
  else
    sudo sh -c 'umask 077; cat > "$1"' sh "$path"
  fi
}

if ! path_exists "$secrets_dir/metrics_token"; then
  token="$(openssl rand -hex 32)"
  printf '%s' "$token" | write_secret "$secrets_dir/metrics_token"
  unset token
  echo "created $secrets_dir/metrics_token"
fi

if ! path_exists "$secrets_dir/grafana_admin_password"; then
  password="$(openssl rand -base64 24)"
  printf '%s' "$password" | write_secret "$secrets_dir/grafana_admin_password"
  unset password
  echo "created $secrets_dir/grafana_admin_password"
fi

if ! path_exists "$secrets_dir/smtp_password"; then
  smtp_password=""
  read -r -s -p "SMTP password: " smtp_password
  printf '\n' >&2
  if [[ -z "$smtp_password" ]]; then
    echo "error: SMTP password must not be empty" >&2
    exit 1
  fi
  printf '%s' "$smtp_password" | write_secret "$secrets_dir/smtp_password"
  unset smtp_password
  echo "created $secrets_dir/smtp_password"
fi

if [[ "$skip_chown" == "1" ]]; then
  chmod 0400 "$secrets_dir/metrics_token" "$secrets_dir/grafana_admin_password" "$secrets_dir/smtp_password"
  chmod 0700 "$secrets_dir"
elif [[ "$euid" == "0" ]]; then
  chown 65534:65534 "$secrets_dir/metrics_token" "$secrets_dir/smtp_password"
  chown 472:472 "$secrets_dir/grafana_admin_password"
  chmod 0400 "$secrets_dir/metrics_token" "$secrets_dir/grafana_admin_password" "$secrets_dir/smtp_password"
  chown root:root "$secrets_dir"
  chmod 0700 "$secrets_dir"
else
  sudo chown 65534:65534 "$secrets_dir/metrics_token" "$secrets_dir/smtp_password" || {
    echo "error: cannot chown the metrics and SMTP secrets with sudo" >&2
    exit 1
  }
  sudo chown 472:472 "$secrets_dir/grafana_admin_password" || {
    echo "error: cannot chown the Grafana secret with sudo" >&2
    exit 1
  }
  sudo chmod 0400 "$secrets_dir/metrics_token" "$secrets_dir/grafana_admin_password" "$secrets_dir/smtp_password" || {
    echo "error: cannot chmod the secrets with sudo" >&2
    exit 1
  }
  sudo chown root:root "$secrets_dir" || {
    echo "error: cannot chown $secrets_dir with sudo" >&2
    exit 1
  }
  sudo chmod 0700 "$secrets_dir" || {
    echo "error: cannot chmod $secrets_dir with sudo" >&2
    exit 1
  }
fi

cat <<EOF

Next steps (no secret is printed by this script):
  1. Append the token to /etc/openward.env without echoing it:
     sudo sh -c 'printf "\nMETRICS_TOKEN=" >> /etc/openward.env; cat "\$1" >> /etc/openward.env; printf "\n" >> /etc/openward.env' sh "$secrets_dir/metrics_token"
  2. Restart OpenWard: sudo systemctl restart openward
  3. Fill observability/.env.observability from its example, then: ./scripts/render-alertmanager.sh && ./scripts/render-prometheus.sh
  4. Start the stack: docker compose -f docker-compose.observability.yml up -d
EOF
