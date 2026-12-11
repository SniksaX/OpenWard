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

The database schema is created with `CREATE TABLE IF NOT EXISTS`; the server does
**not** migrate older tables. If a release adds columns or constraints, stop the
API and recreate the database:

```bash
sudo systemctl stop openward
rm -f /data/database.db /data/database.db-wal /data/database.db-shm   # or $DB_PATH*
sudo systemctl start openward
```

Then seed the first admin again (or restore from a backup) and re-deploy peers.

Prebuilt release tarballs for Linux amd64/arm64 are published with a
`SHA256SUMS` file — see [the latest release](https://github.com/SniksaX/OpenWard/releases/latest).
The dashboard export is included, so no Node.js toolchain is needed on the
gateway.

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
