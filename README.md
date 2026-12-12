<h1 align="center">
  <img src="docs/assets/openward-header.png" alt="OpenWard" width="720">
</h1>

<p align="center">
  Zone-Based Zero Trust Network Access (ZTNA) built on WireGuard.
</p>

<p align="center">
  <a href="https://github.com/SniksaX/OpenWard/releases"><img alt="version" src="https://img.shields.io/github/v/release/SniksaX/OpenWard?label=version&color=blue"></a>
  <a href="https://github.com/SniksaX/OpenWard/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/SniksaX/OpenWard/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="license" src="https://img.shields.io/github/license/SniksaX/OpenWard?color=green"></a>
  <img alt="go" src="https://img.shields.io/github/go-mod/go-version/SniksaX/OpenWard?color=00ADD8">
</p>

**[Latest release](https://github.com/SniksaX/OpenWard/releases/latest)** · [Changelog](CHANGELOG.md)

## What's new in v0.7.2

- Optional `GRAFANA_BIND=10.200.200.1` lets admin VPN peers open Grafana on the gateway address; the default stays loopback-only.
- New `scripts/observability.sh` wrapper validates the bind and reuses the observability env file.
- The OpenWard binary is unchanged from v0.7.1.

## What's new in v0.7.1

- Fixed the observability stack failing to start on hosts where `no-new-privileges` breaks container exec.
- The rendered Alertmanager config is now readable by the container user, and a runtime smoke test plus `--check-running` catch these problems.
- The OpenWard binary is unchanged from v0.7.0.

## What's new in v0.7.0

- Firewall drop counters, endpoint change tracking, and a `METRICS_TOKEN` for container scrapes.
- Docker Compose observability stack with Prometheus, Alertmanager, Grafana and alert rules for all five signals.
- The MCP `firewall_rules` tool now errors past 32 KiB instead of truncating; the Wardbell design document is added.

<p align="center">
  <img src="docs/assets/screenshots/dashboard.png" alt="Dashboard" width="100%">
</p>

<p align="center">
  <img src="docs/assets/screenshots/peers.png" alt="Peers" width="49%">
  <img src="docs/assets/screenshots/deploy.png" alt="Deploy" width="49%">
</p>

<p align="center">
  <img src="docs/assets/screenshots/add-device.png" alt="Add device" width="100%">
</p>

## Overview

Standard VPNs often provide "flat" networks  once a user connects, they can ping
and access any other device on the network. **OpenWard fixes this.**

Instead of a flat topology, OpenWard assigns every provisioned identity (peer) to
a specific **Access Zone** based on its allocated IP address. Strict `iptables`
firewall rules are enforced at the network interface level so devices can only
communicate with authorized endpoints.

OpenWard is three parts:

1. **The WireGuard Gateway**  a Linux server running WireGuard and `iptables`
   that routes and firewalls the traffic.
2. **The Backend**  a Go API (`database/sql` + SQLite, `net/http`) that runs
   **on the gateway**, owns `/etc/wireguard/wg0.conf` and regenerates it from the
   database whenever peers change. No SSH orchestration, no agents.
3. **The Frontend**  a Next.js dashboard exported as static files and served by
   the Go binary from `SERVE_DIR`. One origin, no separate web server.

## Access zones

OpenWard uses a `/24` subnet (`10.200.200.0/24`), mathematically segmented into 6
zones. The firewall rules act as a one-way mirror: humans can access servers (if
permitted), but servers cannot initiate connections to humans (preventing
malware/ransomware spread).

| Zone | IP Range | Capacity | Network Privileges & Restrictions |
| :--- | :--- | :--- | :--- |
| **Admins** | `.2 - .15` | 14 | **Full Access.** Can access all servers and other devices. The API only accepts admin calls from this range. |
| **Hidden Servers** | `.16 - .49` | 34 | **Isolated.** Accessible *only* by Admins. Cannot initiate outbound connections to any human devices. |
| **Shared Servers** | `.50 - .99` | 50 | **Standard Access.** Accessible by Admins and Employees. Cannot initiate outbound connections to humans. |
| **Employees** | `.100 - .149` | 50 | **Restricted.** Can access Shared Servers and the Internet. *Blocked* from reaching Admins, Hidden Servers, Guests, or other Employees. |
| **Gamers** | `.150 - .199` | 50 | **Isolated Tier.** Can access the Internet and other Gamers. *Blocked* from Admins, Servers, Employees, and Guests. |
| **Guests** | `.200 - .254` | 55 | **Internet Only.** Cannot initiate connections to *anything* inside the VPN subnet. |

## Quick install

Grab the latest Linux tarball (use `openward-linux-arm64` on ARM), verify it
against the published checksums, and extract it:

```bash
cd /tmp
curl -fsSLO https://github.com/SniksaX/OpenWard/releases/latest/download/openward-linux-amd64.tar.gz
curl -fsSLO https://github.com/SniksaX/OpenWard/releases/latest/download/SHA256SUMS
sha256sum -c SHA256SUMS --ignore-missing
sudo install -d /opt/openward
sudo tar -xzf openward-linux-amd64.tar.gz -C /opt/openward
```

The archive extracts into `/opt/openward` (binary at `/opt/openward/openward`,
built dashboard in `/opt/openward/dist`) together with `.env.example`, `LICENSE`,
`README.md` and `CHANGELOG.md`. It never overwrites the database or `wg0.conf`.
Continue with the [setup guide](docs/setup.md) to configure WireGuard, the
environment and the first admin peer. If you prefer building from source, the
setup guide covers `make dist` and the Go build as well.

## Documentation

- [Setup](docs/setup.md)  gateway prerequisites, keys, environment and first admin peer.
- [Operations](docs/operations.md)  how `wg0.conf` is generated, key coherence, upgrades and troubleshooting.
- [Backend API](backend/README.md)  API-level detail for the Go service.

## License

MIT  see [LICENSE](LICENSE).
