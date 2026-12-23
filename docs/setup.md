# Setup

This guide covers installing OpenWard on a WireGuard gateway, from the first
`wg-quick up` to a running dashboard. For day-to-day ownership of `wg0.conf`,
key management and troubleshooting see [operations.md](operations.md).

## 1. Prerequisites

* A Linux server (Ubuntu/Debian recommended) with a public IP.
* `wireguard-tools` and `iptables` installed.
* IP forwarding enabled.

```bash
sudo modprobe wireguard
echo "net.ipv4.ip_forward = 1" | sudo tee /etc/sysctl.d/99-openward.conf
sudo sysctl -p /etc/sysctl.d/99-openward.conf
sudo apt-get install -y wireguard-tools iptables
```

Confirm your egress interface name with `ip -o link`. If it is not `ens3`,
set `WG_EGRESS_IFACE`.

## 2. Generate server keys

```bash
umask 077
wg genkey | tee server.private | wg pubkey > server.public
openssl rand -base64 32          # APP_SECRET
```

Keep `server.private` somewhere safe and outside the repo. If the only copy of
your private key ends up inside `wg0.conf`, a bad regeneration loses it
permanently.

## 3. Bootstrap `wg0.conf`

You need a minimal config for the very first `wg-quick up`. The API replaces it
entirely once it runs - zone rules and all - so keep this short:

```ini
[Interface]
Address = 10.200.200.1/24
ListenPort = 51820
PrivateKey = <YOUR_SERVER_PRIVATE_KEY>
```

## 4. Start WireGuard

```bash
sudo systemctl enable --now wg-quick@wg0
sudo wg show
```

Once the API rewrites the file, apply changes without dropping the tunnel:

```bash
sudo wg syncconf wg0 <(wg-quick strip wg0)
```

## 5. Firewall

The API listens on `:4444`, on all interfaces. Restrict it to the tunnel - the
dashboard has no business being reachable from the internet:

```bash
sudo ufw allow 51820/udp comment 'WireGuard'
sudo ufw allow from 10.200.200.0/24 to any port 4444 proto tcp comment 'OpenWard UI via WireGuard'
sudo ufw status numbered
```

Since the service binds `0.0.0.0` by default, this rule is the only thing
keeping the dashboard private. Confirm it is in place before the first start.
To bind only the tunnel address instead, set
`OPENWARD_LISTEN_ADDR=10.200.200.1:4444`; `wg0` must then be up before OpenWard
starts, otherwise the bind fails and the service exits.

## 6. Environment

Copy `.env.example` to `/etc/openward.env`. Production (`APP_ENV` not `dev`)
refuses to start unless the WireGuard keys and endpoint parse.

For a systemd install, empty `DB_PATH` in `/etc/openward.env` (`DB_PATH=`).
`.env.example` ships `DB_PATH=/data/database.db` for the Docker image; with an
empty value the server uses `./database.db`, resolved under
`WorkingDirectory=/opt/openward`. Never delete that file - `wg0.conf` is
regenerated from it, and an empty database means zero peers.

| Variable | Required in production | Notes |
| :--- | :--- | :--- |
| `APP_SECRET` | yes, ≥32 bytes | JWT HMAC |
| `OPENWARD_JWT_TTL` | no | JWT lifetime as a Go duration, default `8h`; accepted range `5m` to `24h`, any other value logs a warning and uses `8h` |
| `APP_ENV` | no | `dev` skips WG key checks and writes wg conf to a temp file |
| `ALLOW_INSECURE_LOCAL` | no | only with `APP_ENV=dev`: bypasses `RequireAdminIP` |
| `TRUSTED_PROXY` | no | if unset, `X-Forwarded-For` is ignored |
| `METRICS_ALLOWED_IPS` | no | comma-separated IPv4 scrapers in the `hidden_server` or `shared_server` range that may read `/metrics` with `METRICS_TOKEN`; no CIDR, max 16, invalid entries are logged and skipped |
| `CORS_ORIGIN` | no | **dev-only**; comma-separated exact origins; unset in production |
| `DB_PATH` | no | default `./database.db` |
| `SERVE_DIR` | no | default `./dist` |
| `OPENWARD_LISTEN_ADDR` | no | API listen address as `host:port`, default `:4444`; the host may be empty, the port must be 1 to 65535; an invalid value stops startup |
| `WG_SERVER_PRIVATE_KEY` | yes | must match the live interface - see the coherence check |
| `WG_SERVER_PUBLIC_KEY` | yes | same |
| `WG_SERVER_ENDPOINT` | yes | public `host:port` clients dial; UDP 51820 must be reachable |
| `WG_EGRESS_IFACE` | no | default `ens3`; NAT `-o` interface |
| `WG_CONFIG_PATH` | no | default `/etc/wireguard/wg0.conf` |
| `ADMIN_USERNAME` | first boot | seeds the first user; all three `ADMIN_*` required together |
| `ADMIN_EMAIL` | first boot | |
| `ADMIN_PASSWORD` | first boot | ≥12 characters; remove from the environment once the user exists |

If the `openward` unit uses `Environment=` lines instead of
`EnvironmentFile=`, add `METRICS_TOKEN` and `METRICS_ALLOWED_IPS` through a
systemd drop-in: `sudo systemctl edit openward`, add the two `Environment=`
lines, set the override file to mode 0600, then run
`sudo systemctl daemon-reload` and `sudo systemctl restart openward`. See
`docs/observability.md` for the exact example.

The observability stack uses its own file, `observability/.env.observability`.
The settings that change where it runs are:

| Variable | Default | Notes |
| :--- | :--- | :--- |
| `OPENWARD_METRICS_TARGET` | `127.0.0.1:4444` | Prometheus scrape target for OpenWard; on a monitor host use the gateway tunnel address (`10.200.200.1:4444`), then run `./scripts/render-prometheus.sh` |
| `OBS_VPN_BIND` | loopback only | UI bind address: an address in `127.0.0.0/8`, `10.200.200.1`, or a `10.200.200.0/24` address present on a local interface |

### Settings

The admin-only Settings page at `/dashboard/settings` edits a small whitelisted
set. Values are stored in the SQLite `settings` table, every successful change
writes one `settings_events` audit row in the same transaction, and the page
shows the last 20 audit rows. `GET /api/settings` and `PUT /api/settings/{key}`
require an admin-zone source address and an admin JWT.

| UI setting | Meaning | Rules |
| :--- | :--- | :--- |
| `metrics_allowed_ips` | Extra IPv4 scrapers allowed to read `/metrics` with `METRICS_TOKEN` | Same parser as `METRICS_ALLOWED_IPS`: hidden_server `10.200.200.16-49` or shared_server `10.200.200.50-99`, no CIDR, maximum 16, no duplicates. Invalid entries reject the whole update with per-entry reasons. A saved value overrides `METRICS_ALLOWED_IPS`; the middleware updates in memory without a restart. The token is still required and no admin access is granted. |
| `grafana_url` | Header Grafana button target | Absolute `http` or `https` URL, at most 2048 characters, no embedded credentials. Empty uses the current browser host and the default port. |
| `prometheus_url` | Header Prometheus button target | Same URL rules; empty uses the default host and port. |
| `alertmanager_url` | Header Alertmanager button target | Same URL rules; empty uses the default host and port. |

The source badge shows whether the effective value came from the database,
`METRICS_ALLOWED_IPS` (`env`), or the empty default. The following stay
environment-only and are never editable through the API or UI:

- Zone ranges: they gate peer allocation and access policy; changing them from a
  browser session could widen access without a firewall review.
- Firewall policy: it is host-level and needs privileged apply/reload, so it
  stays with the operator and the firewall tooling.
- WireGuard keys and interface settings: they are root-owned identity material
  and must not enter the settings database.
- `APP_SECRET`, `METRICS_TOKEN` and other secrets: they are bootstrap secrets.
  They are never stored in SQLite, never returned by the settings API, and never
  shown in the UI.

Unknown keys and unknown JSON fields are rejected with HTTP 400, and request
bodies are capped.

## 7. Bootstrapping the first admin peer

`RequireAdminIP` only accepts `10.200.200.2`–`.15`. Login and every admin API are
blocked until an admin peer is connected from that range - and you need the API
to create that peer. Seeding `ADMIN_*` creates a **user**, not a peer.

One-time sequence:

1. Set `ADMIN_USERNAME`, `ADMIN_EMAIL`, `ADMIN_PASSWORD` and start once so the
   users table is not empty.
2. Temporarily set `APP_ENV=dev` **and** `ALLOW_INSECURE_LOCAL=true`. Restart.
   A loud warning is printed. This is the only supported way to reach
   `POST /api/login` and `POST /api/createPeer` from outside the tunnel.
3. Log in, deploy a peer with network role `admin`. The browser creates the
   device key and shows the client config once: save it before leaving the page,
   import it and bring the tunnel up.
4. Unset both variables. Restart. Further API calls must come from that admin
   peer's VPN address.
5. Remove `ADMIN_PASSWORD` from the environment.

Never leave `ALLOW_INSECURE_LOCAL=true` on a publicly reachable address.

## 8. Building from source

The Go binary is cheap to build and can be compiled on the gateway. **The
Next.js build is not** - it peaks around 1.5 GB, which will trip the OOM killer
on a small VPS running other services. Build the frontend on a workstation and
ship the output (the release tarballs already contain a built `dist/`).

### Frontend

```bash
make dist
grep -rl '127.0.0.1' dist/ || echo "clean"
```

`make dist` runs the Next.js export with `NEXT_PUBLIC_API_URL=` forced empty, so
a local `frontend/.env.local` cannot leak a dev API URL into the bundle. The
`grep` is the proof: if it prints file names, do not ship the build.

Copy it to the gateway:

```bash
scp -P <ssh_port> -r dist <user>@<gateway>:~/OpenWard/backend/
```

### Backend

On the gateway:

```bash
cd backend
go build -o openward ./src
# or stamp a version:
# go build -ldflags "-X main.version=v0.4.2" -o openward ./src
```

With CGO enabled (the default when a C compiler is present) the binary uses the
bundled SQLite driver; the release artifacts are built with `CGO_ENABLED=1`.

## 9. Running it

```bash
sudo systemctl enable --now openward
systemctl is-active openward
sudo journalctl -u openward -n 5 --no-pager
curl -s -o /dev/null -w '%{http_code}\n' http://10.200.200.1:4444/
```

Then confirm the generated config is what you expect:

```bash
sudo grep -c '^PostUp' /etc/wireguard/wg0.conf
sudo grep '^PrivateKey' /etc/wireguard/wg0.conf | cut -d' ' -f3 | wg pubkey
sudo wg show
```

### systemd unit

```ini
[Unit]
Description=OpenWard
After=wg-quick@wg0.service
Requires=wg-quick@wg0.service

[Service]
WorkingDirectory=/opt/openward
EnvironmentFile=/etc/openward.env
ExecStart=/opt/openward/openward
Restart=on-failure

[Install]
WantedBy=multi-user.target
```

`SERVE_DIR` and `DB_PATH` default to `./dist` and `./database.db`, both relative
to `WorkingDirectory`. For a source build (section 8), point `WorkingDirectory`
and `ExecStart` at this repository's `backend/` folder instead, for example
`ExecStart=/home/<user>/OpenWard/backend/openward`.

## 10. Docker (alternative)

`docker compose up -d` from the repo root. The compose file uses
`network_mode: host`, `NET_ADMIN`, `/dev/net/tun`, and bind-mounts
`/etc/wireguard` read-write.

Two things to know before choosing this route:

* The container runs as **root** and holds `NET_ADMIN` plus the host network
  namespace. It is not meaningfully isolated - a deliberate trade-off for a
  service whose job is reconfiguring the host's WireGuard interface.
* The compose file mounts a **named volume** at `/data`, so the container starts
  with an empty database. No peers means `wg0.conf` is regenerated with zero
  `[Peer]` blocks, which kills the tunnel at the next reload.

Point `WG_CONFIG_PATH` at a scratch file for a first run and diff the output
against your live config before letting the container touch `/etc/wireguard`.
