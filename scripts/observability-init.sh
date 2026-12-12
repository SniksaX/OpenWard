#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
secrets_dir="${OBS_SECRETS_DIR:-$root/observability/secrets}"
case "$secrets_dir" in
  /*) ;;
  *) secrets_dir="$root/$secrets_dir" ;;
esac
skip_chown="${OBS_SKIP_CHOWN:-0}"

check_mode="false"
if [[ ${1:-} == "--check" ]]; then
  check_mode="true"
elif [[ $# -gt 0 ]]; then
  echo "usage: $0 [--check]" >&2
  exit 2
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

umask 077

if [[ "$check_mode" == "true" ]]; then
  problems=0
  for name in metrics_token grafana_admin_password smtp_password; do
    path="$secrets_dir/$name"
    if [[ ! -f "$path" ]]; then
      echo "problem: missing $path" >&2
      problems=1
      continue
    fi
    mode="$(stat -c '%a' "$path")"
    if [[ "$mode" != "400" ]]; then
      echo "problem: $path mode is $mode, want 400" >&2
      problems=1
    fi
    if [[ "$skip_chown" != "1" ]]; then
      uid="$(stat -c '%u' "$path")"
      want="$(owner_for "$name")"
      if [[ "$uid" != "$want" ]]; then
        echo "problem: $path owner is $uid, want $want" >&2
        problems=1
      fi
    fi
    if [[ ! -s "$path" ]]; then
      echo "problem: $path is empty" >&2
      problems=1
    fi
  done
  if [[ -f "$secrets_dir/metrics_token" ]]; then
    length="$(wc -c < "$secrets_dir/metrics_token" | tr -d ' ')"
    if ((length < 32)); then
      echo "problem: metrics_token is $length bytes, want at least 32" >&2
      problems=1
    fi
  fi

  if command -v ss >/dev/null 2>&1; then
    listeners="$(ss -ltn 2>/dev/null || true)"
    for port in 3000 9090 9093 9094; do
      if [[ -z "$listeners" ]]; then
        break
      fi
      while IFS= read -r line; do
        [[ -z "$line" ]] && continue
        if [[ "$port" == "9094" ]]; then
          echo "problem: unexpected listener on port 9094: $line" >&2
          problems=1
        elif [[ "$line" == *"127.0.0.1:$port"* || "$line" == *"[::1]:$port"* ]]; then
          continue
        else
          echo "problem: port $port is not loopback only: $line" >&2
          problems=1
        fi
      done < <(printf '%s\n' "$listeners" | grep -E "[:.]$port([[:space:]]|$)" || true)
    done
  else
    echo "problem: ss is required for the listener check" >&2
    problems=1
  fi

  if ((problems != 0)); then
    exit 1
  fi
  echo "OK"
  exit 0
fi

require openssl
if [[ "$skip_chown" != "1" && "$(id -u)" != "0" ]]; then
  require sudo
fi

if [[ ! -d "$secrets_dir" ]]; then
  if [[ "$skip_chown" == "1" ]]; then
    mkdir -m 0700 "$secrets_dir"
  elif [[ "$(id -u)" == "0" ]]; then
    install -d -m 0700 "$secrets_dir"
  else
    sudo install -d -m 0700 "$secrets_dir" || {
      echo "error: cannot create $secrets_dir with sudo" >&2
      exit 1
    }
  fi
fi

if [[ ! -f "$secrets_dir/metrics_token" ]]; then
  token="$(openssl rand -hex 32)"
  printf '%s' "$token" > "$secrets_dir/metrics_token"
  unset token
  echo "created $secrets_dir/metrics_token"
fi

if [[ ! -f "$secrets_dir/grafana_admin_password" ]]; then
  password="$(openssl rand -base64 24)"
  printf '%s' "$password" > "$secrets_dir/grafana_admin_password"
  unset password
  echo "created $secrets_dir/grafana_admin_password"
fi

if [[ ! -f "$secrets_dir/smtp_password" ]]; then
  smtp_password=""
  read -r -s -p "SMTP password: " smtp_password
  printf '\n' >&2
  if [[ -z "$smtp_password" ]]; then
    echo "error: SMTP password must not be empty" >&2
    exit 1
  fi
  printf '%s' "$smtp_password" > "$secrets_dir/smtp_password"
  unset smtp_password
  echo "created $secrets_dir/smtp_password"
fi

if [[ "$skip_chown" == "1" ]]; then
  chmod 0400 "$secrets_dir/metrics_token" "$secrets_dir/grafana_admin_password" "$secrets_dir/smtp_password"
  chmod 0700 "$secrets_dir"
else
  if [[ "$(id -u)" == "0" ]]; then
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
fi

cat <<EOF

Next steps (no secret is printed by this script):
  1. Append the token to /etc/openward.env without echoing it:
     sudo sh -c 'printf "\nMETRICS_TOKEN=" >> /etc/openward.env; cat "\$1" >> /etc/openward.env; printf "\n" >> /etc/openward.env' sh "$secrets_dir/metrics_token"
  2. Restart OpenWard: sudo systemctl restart openward
  3. Fill observability/.env.observability from its example, then: ./scripts/render-alertmanager.sh
  4. Start the stack: docker compose -f docker-compose.observability.yml up -d
EOF
