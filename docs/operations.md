# Operations

Everything you need once OpenWard is running: how `wg0.conf` is generated, how to
keep keys coherent, how to upgrade, and what to check when something breaks.
For first-time installation see [setup.md](setup.md).

## How `wg0.conf` is managed

**Read this before touching anything.**

`wg0.conf` is a **generated artifact**, not a file you hand-edit. On every peer
creation or revocation, `SyncWgConfig` renders the whole file from a Go template
and atomically replaces it (unique `0600` temp file in the target directory,
`fsync`, then `rename`).

What comes from where:

| Part of the file | Source |
| :--- | :--- |
| `Address`, `ListenPort` | hardcoded in the template |
| All `PostUp` / `PostDown` zone rules | hardcoded in the template |
| `PrivateKey` | **`WG_SERVER_PRIVATE_KEY` from the environment** |
| `MASQUERADE -o <iface>` | `WG_EGRESS_IFACE` (default `ens3`) |
| Every `[Peer]` block | the SQLite database (`GetActivePeers()`) |

Two consequences worth internalising:

**Hand edits do not survive.** Anything you add to the file is erased at the next
sync. Change the template, not the file.

**A mismatched `WG_SERVER_PRIVATE_KEY` is a silent time bomb.** `SyncWgConfig`
writes the file but does **not** reload the interface. If the environment holds a
different key than the live tunnel, the file is quietly poisoned while everything
keeps working — and the failure only surfaces at the next reboot, when
`wg-quick` reads it and every client is rejected. If SSH is restricted to the VPN
range, that means losing access to the box.

### Key coherence check

Run this whenever you change a key, and before restarting the service. All three
lines must be identical:

```bash
sudo grep '^WG_SERVER_PRIVATE_KEY=' /etc/openward.env | cut -d= -f2- | wg pubkey
sudo grep '^PrivateKey' /etc/wireguard/wg0.conf | cut -d' ' -f3 | wg pubkey
sudo wg show wg0 public-key
```

### Applying config changes

`SyncWgConfig` changes the file only; apply it to the live interface without
dropping the tunnel:

```bash
sudo wg syncconf wg0 <(wg-quick strip wg0)
```

## Upgrading

This section covers a release install in `/opt/openward` (the tarball layout from
the quick install). Upgrades replace the binary and the static `dist/` only; the
database and `wg0.conf` are never part of the archive.

> **Never delete `database.db`.** It is the source of truth for every user and
> peer: `wg0.conf` is regenerated from it, and an empty database means zero
> peers, which drops the tunnel on the next reload.

The commands below require the `sqlite3` CLI on the gateway
(`sudo apt-get install -y sqlite3`).

### 1. Back up

Record the live peer count, stop the service, and take a consistent snapshot.
Use the SQLite backup command rather than copying the file while it is open, and
keep the backup private:

```bash
(
set -euo pipefail
umask 077
backup="/var/backups/openward/$(date +%Y%m%d-%H%M%S)"
sudo wg show wg0 peers | wc -l   # record this number
sudo systemctl stop openward
sudo install -d -m 0700 "$backup"
sudo install -m 0755 /opt/openward/openward "$backup/openward"
sudo cp -a /opt/openward/dist "$backup/dist"
sudo cp -a /etc/wireguard/wg0.conf "$backup/wg0.conf"
sudo sqlite3 /opt/openward/database.db ".backup '$backup/database.db'"
)
```

### 2. Install the new release

```bash
cd /tmp
curl -fsSLO "https://github.com/SniksaX/OpenWard/releases/latest/download/openward-linux-amd64.tar.gz"
curl -fsSLO "https://github.com/SniksaX/OpenWard/releases/latest/download/SHA256SUMS"
sha256sum -c SHA256SUMS --ignore-missing
sudo install -d /opt/openward
sudo tar -xzf openward-linux-amd64.tar.gz -C /opt/openward
sudo systemctl start openward
```

Use `openward-linux-arm64.tar.gz` on ARM. The archive extracts `openward`,
`dist/`, `.env.example`, `LICENSE`, `README.md` and `CHANGELOG.md` into
`/opt/openward`; it never contains `database.db` or `wg0.conf`.

### 3. Verify

```bash
curl -fsS http://127.0.0.1:4444/api/healthCheck
sudo wg show wg0 peers | wc -l
```

`healthCheck` must return HTTP 200, and the peer count must match the number you
recorded before the upgrade. If either check fails, roll back.

### 4. Roll back

```bash
(
set -euo pipefail
backup="/var/backups/openward/<timestamp>"
sudo systemctl stop openward
sudo install -m 0755 "$backup/openward" /opt/openward/openward
sudo cp -a "$backup/dist/." /opt/openward/dist/
sudo cp -a "$backup/wg0.conf" /etc/wireguard/wg0.conf
sudo sqlite3 /opt/openward/database.db ".restore '$backup/database.db'"
sudo systemctl start openward
)
```

`.restore` writes the backed-up database back in place; do not delete or recreate
the file. Re-run the step 3 health check and peer count after rolling back.

Databases created before the `peers.user_id` foreign key was added are not
migrated automatically. That is a one-time schema change for very old installs
(see [`backend/README.md`](../backend/README.md)), not part of a normal upgrade.

## Metrics

`GET /metrics` serves Prometheus metrics from a private registry. The route is
wrapped in `RequireAdminIP`, so it only answers requests whose source address is
`10.200.200.2` to `10.200.200.15`. A scraper running on the gateway itself is
refused: requests to `127.0.0.1:4444` or `10.200.200.1:4444` do not come from an
admin peer. Run the scraper on an admin peer, or scrape the gateway from a host
that is itself an admin peer.

| Metric | Type | Labels | Meaning |
| :--- | :--- | :--- | :--- |
| `openward_peers_active` | gauge | `zone` | Active peers per zone. Every zone is present, including zeros. |
| `openward_peer_last_handshake_age_seconds` | gauge | `peer`, `ip`, `zone` | Seconds since the last handshake. No series for peers that never handshaked. |
| `openward_peer_receive_bytes_total` | counter | `peer`, `ip`, `zone` | Bytes received from the peer since the interface started. |
| `openward_peer_transmit_bytes_total` | counter | `peer`, `ip`, `zone` | Bytes transmitted to the peer since the interface started. |
| `openward_wireguard_scrape_success` | gauge | none | `1` when the live WireGuard stats were read, `0` when they failed. `openward_peers_active` is still served from the database. |
| `openward_http_request_duration_seconds` | histogram | `route`, `method`, `code` | Duration of `/api` requests. `route` is the ServeMux pattern, never the raw path. |

Scrape from an admin peer:

```yaml
scrape_configs:
  - job_name: openward
    metrics_path: /metrics
    static_configs:
      - targets: ["10.200.200.1:4444"]
```

`/api/streamStats` is not instrumented because it is a long-lived SSE stream that
needs the original `http.Flusher`.

## Troubleshooting

| Symptom | Cause |
| :--- | :--- |
| Dashboard loads, requests hang, devtools shows `127.0.0.1:4444` | frontend built without `NEXT_PUBLIC_API_URL=` |
| Dashboard unreachable, TCP times out, ICMP works | no UFW rule for `4444` — check `journalctl -kf \| grep 4444` for `[UFW BLOCK]` |
| Every client fails after a reboot, nothing changed in between | `WG_SERVER_PRIVATE_KEY` did not match the live key when `SyncWgConfig` last ran |
| Login returns 403 | request is not coming from `10.200.200.2`–`.15` |
| Blank page, API 404s on known routes | frontend and binary built from different commits |
| Stale UI after copying a new `dist/` | browser cache — hard-refresh with `Ctrl+Shift+R` |

## Project structure

* [`/backend`](../backend) — Go API, SQLite, runs on the gateway and owns
  `wg0.conf`. See [`backend/README.md`](../backend/README.md) for API-level
  detail.
* [`/frontend`](../frontend) — Next.js dashboard, static export served by the Go
  binary.
* [`/docs`](./) — setup and operations guides.
