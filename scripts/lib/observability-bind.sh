#!/usr/bin/env bash
# Shared rule for GRAFANA_BIND: exactly 10.200.200.1, or an IPv4 address in
# 127.0.0.0/8. Never empty, never a wildcard, never a hostname, never a public
# or other zone address. It mirrors the MCP_ADDR rule: an explicit address only.

valid_grafana_bind() {
  local bind="${1:-}"
  if [[ "$bind" == "10.200.200.1" ]]; then
    return 0
  fi
  if [[ ! "$bind" =~ ^127\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]]; then
    return 1
  fi
  local octet
  for octet in "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}"; do
    if ((10#$octet > 255)); then
      return 1
    fi
  done
  return 0
}

grafana_bind_message() {
  printf '%s' "GRAFANA_BIND must be 10.200.200.1 or an address in 127.0.0.0/8 (never empty, 0.0.0.0, ::, a hostname or another address)"
}
