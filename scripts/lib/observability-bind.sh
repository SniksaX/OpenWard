#!/usr/bin/env bash
# Shared rule for OBS_VPN_BIND: an address in 127.0.0.0/8, the gateway address
# 10.200.200.1, or any other IPv4 in the 10.200.200.0/24 tunnel subnet that is
# present on a local interface. Never empty, never a wildcard, never a hostname,
# never a public or other zone address. Default (unset) stays loopback only.
valid_obs_vpn_bind() {
  local bind="${1:-}" octet
  if [[ "$bind" == "10.200.200.1" ]]; then
    return 0
  fi
  if [[ "$bind" =~ ^127\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]]; then
    local candidate
    for candidate in "${BASH_REMATCH[1]}" "${BASH_REMATCH[2]}" "${BASH_REMATCH[3]}"; do
      if ((10#$candidate > 255)); then
        return 1
      fi
    done
    return 0
  fi
  if [[ "$bind" =~ ^10\.200\.200\.([0-9]{1,3})$ ]]; then
    octet="${BASH_REMATCH[1]}"
    if ((10#$octet < 1 || 10#$octet > 254)); then
      return 1
    fi
    if command -v ip >/dev/null 2>&1 && ip -4 -o addr show 2>/dev/null | grep -qF "inet ${bind}/"; then
      return 0
    fi
    return 1
  fi
  return 1
}

obs_vpn_bind_message() {
  printf '%s' "OBS_VPN_BIND must be an address in 127.0.0.0/8, 10.200.200.1, or a 10.200.200.0/24 address present on a local interface (never empty, 0.0.0.0, ::, a hostname or another address)"
}
