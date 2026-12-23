<p align="center">
  <img src="frontend/public/openward-mark-gradient.svg" alt="" width="96">
</p>

<h1 align="center">OpenWard</h1>

<p align="center">
  A self-hosted WireGuard gateway that puts every device in a zone and blocks the rest.
</p>

<p align="center">
  <a href="https://github.com/SniksaX/OpenWard/releases"><img alt="version" src="https://img.shields.io/github/v/release/SniksaX/OpenWard?label=version&color=blue"></a>
  <a href="https://github.com/SniksaX/OpenWard/actions/workflows/ci.yml"><img alt="CI" src="https://github.com/SniksaX/OpenWard/actions/workflows/ci.yml/badge.svg"></a>
  <a href="LICENSE"><img alt="license" src="https://img.shields.io/github/license/SniksaX/OpenWard?color=green"></a>
  <img alt="go" src="https://img.shields.io/github/go-mod/go-version/SniksaX/OpenWard?color=00ADD8">
</p>

On a plain WireGuard server, every connected device can usually reach every other one. A guest's phone can scan your NAS, and a compromised server can reach your laptop.

OpenWard gives each device an address in one of six zones and enforces what each zone can reach with `iptables` on the gateway. You manage devices from a web dashboard that only answers inside the VPN.

<p align="center">
  <img src="docs/assets/screenshots/dashboard.png" alt="OpenWard dashboard listing devices with their zone and traffic" width="100%">
</p>

## How it works

```mermaid
flowchart LR
  A[Admin laptop] --> G
  E[Employee laptop] --> G
  U[Guest phone] --> G
  subgraph G [Gateway]
    W[WireGuard + iptables zones]
    B[Go API, SQLite, dashboard]
    B -- writes wg0.conf --> W
  end
  G --> H[Hidden servers]
  G --> S[Shared servers]
```

- One Go binary runs on the gateway, stores its state in SQLite and serves the dashboard.
- It rewrites `/etc/wireguard/wg0.conf` from the database whenever a device is added or revoked.
- Devices use the standard WireGuard app. There is no agent to install.

## Zones

| Zone | Addresses in `10.200.200.0/24` | Can reach inside the VPN |
| :--- | :--- | :--- |
| Admins | `.2` to `.15` | Everything |
| Hidden servers | `.16` to `.49` | Other servers only |
| Shared servers | `.50` to `.99` | Other servers only |
| Employees | `.100` to `.149` | Shared servers |
| Gamers | `.150` to `.199` | Other gamers |
| Guests | `.200` to `.254` | Nothing |

Servers can answer a user device but can never open a connection to one. If a server is compromised, it cannot use the VPN to reach your laptops and phones.

Zones cover traffic between devices. Services running on the gateway itself are protected by its own firewall, which the [setup guide](docs/setup.md) configures.

## Quick install

You need a Linux server with a public IP, WireGuard and `iptables`. Use `openward-linux-arm64` on ARM.

```bash
cd /tmp
curl -fsSLO https://github.com/SniksaX/OpenWard/releases/latest/download/openward-linux-amd64.tar.gz
curl -fsSLO https://github.com/SniksaX/OpenWard/releases/latest/download/SHA256SUMS
sha256sum -c SHA256SUMS --ignore-missing
sudo install -d /opt/openward
sudo tar -xzf openward-linux-amd64.tar.gz -C /opt/openward
```

Then follow the [setup guide](docs/setup.md) for keys, the firewall and the first admin device.

## Wardbell: alerts on unusual activity

Wardbell is an optional service that reads OpenWard's Prometheus metrics every minute and scores the last 15 minutes. It looks for blocked connection attempts between zones, new addresses on admin computers, services going down and unusual traffic. The scoring is deterministic: there is no AI in it today.

It runs in shadow mode, so it sends mail and never blocks anything.

I test it by attacking my own setup. Disposable devices run in Linux network namespaces, and scripts make them misbehave against the real firewall:

| Scenario | What Wardbell did |
| :--- | :--- |
| Guest scans the network | Warning on 19 of 19 checks |
| Gamer probes blocked zones | Warning on 18 of 18 checks |
| Employee probes blocked zones | Warning on 19 of 19 checks |
| Server tries to reach user devices | Critical on 18 of 18 checks, mail after about 1 minute |
| Two machines share one admin key | Warning on 15 of 19 checks |
| Same devices, idle | No mail |

Read these numbers with care. Each scenario ran once with the current rules, the attacks are scripted, and the thresholds are not calibrated. On these noisy attacks, simple Prometheus threshold rules alerted just as fast. Wardbell has not been shown to detect more than they do.

An admin computer that simply changes network triggers the same warning. The mail includes facts such as known network and address flaps to help tell the cases apart.

The first guest scan was missed: its score stayed below the alert threshold. That run led to the rule that catches it now. Details are in [docs/wardbell.md](docs/wardbell.md).

## Should you use it?

OpenWard fits a homelab or a small team that wants fixed, readable rules on one server it owns.

Use [NetBird](https://netbird.io), [Tailscale](https://tailscale.com) or [Headscale](https://headscale.net) if you need direct device-to-device connections, single sign-on or custom access policies. OpenWard has none of these.

Know these limits before you install it:

- **Access follows the device, not the person.** Whoever holds a device's WireGuard key gets its zone. There is no SSO, no MFA and no device health check.
- **The dashboard is trusted code.** Device keys are created in the browser and never sent to the gateway, and the config is shown once. The gateway still serves the dashboard itself, so whoever controls the gateway could change that code.
- **The gateway is a single point of failure.** All VPN traffic goes through it.
- **Zones are fixed.** There is one `/24`, six zones, and no custom rules from the dashboard.
- **No external security audit.** I run it every day on my own servers with a handful of devices.

## Documentation

- [Setup](docs/setup.md): install, keys, environment, first admin device, Docker, build from source
- [Operations](docs/operations.md): upgrades, rollback, metrics, MCP server, attack lab
- [Observability](docs/observability.md): Prometheus, Alertmanager and Grafana
- [Wardbell](docs/wardbell.md): signals, scoring and measured results
- [Backend](backend/README.md): Go service reference
- [Changelog](CHANGELOG.md)

Found a bug or a confusing step? [Open an issue](https://github.com/SniksaX/OpenWard/issues).

## License

[MIT](LICENSE)
