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
keeps working - and the failure only surfaces at the next reboot, when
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

Upgrading from a release before 0.8.0 adds the `users.token_version` column at
startup and invalidates every existing dashboard session: all users must log in
again. Rolling back to an older binary keeps working with the new column.

#### Upgrading to browser-created device keys

Releases up to 0.8.0 stored each device config, private key included, in the
database. The first start of a newer release erases them:

- **It cannot be undone.** Existing configs can no longer be downloaded from the
  dashboard. If you need a copy, export it before upgrading. A device that loses
  its config must be revoked and created again.
- **Connected devices keep working.** Peers, `wg0.conf` and live tunnels do not
  change.
- **Older backups still contain the keys.** This includes the backup from step 1.
  Once the upgrade is verified, delete every backup made before it, or revoke and
  recreate those devices.
- The database file is rewritten once, so keep free disk space of about twice its
  size and close other programs that use it. If the erase fails, OpenWard does not
  start and logs the failed step; fix the cause and start it again.
- Rolling back the binary works, but restoring the older database brings the
  stored keys back until the next upgrade.

Scripts that call `POST /api/createPeer` must now send `public_key`, see
[`backend/README.md`](../backend/README.md).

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

For the full observability stack (Prometheus, Alertmanager, Grafana and alert rules), see [observability.md](observability.md).

## MCP server

OpenWard can expose a read-only MCP server over streamable HTTP so an MCP client
such as Konsolai can inspect the gateway. It is disabled unless `MCP_TOKEN` is
set.

### Enable

```bash
openssl rand -hex 32          # use the output as MCP_TOKEN
```

Set `MCP_TOKEN` to that value and optionally set `MCP_ADDR` (default
`10.200.200.1:4445`). The token must be at least 32 characters, otherwise the
server stays disabled and one error is logged. `MCP_ADDR` must be an IP address
in `127.0.0.0/8` or `10.200.200.0/24`; wildcard addresses are rejected. An
invalid MCP configuration or a failed bind is logged and never stops the
dashboard API on `:4444`.

Open the port only to the admin zone:

```bash
sudo ufw allow from 10.200.200.0/28 to 10.200.200.1 port 4445 proto tcp
```

Every request must come from an admin peer source address (`10.200.200.2` to
`10.200.200.15`) and must send `Authorization: Bearer <MCP_TOKEN>`. The source
address is read from `RemoteAddr` only, the token is compared in constant time,
`X-Forwarded-For` is ignored, and there is no dev bypass. The token is never
logged and never included in errors.

### Tools

All tools are read-only and take no arguments. They never return private keys,
preshared keys, or client configs.

| Tool | Contents |
| :--- | :--- |
| `wg_status` | Interface up, listen port, public key, kernel peer count, and drift between the database and the kernel. |
| `list_peers` | Active peers with name, IP, zone, handshake age, receive bytes, and transmit bytes. |
| `memory` | `/proc/meminfo`. |
| `top_processes` | Ten largest processes by RSS, name and pid only. |
| `disk_usage` | `statfs` of `/`. |
| `uptime_load` | `/proc/uptime` and `/proc/loadavg`. |
| `firewall_rules` | `iptables -S FORWARD` and `iptables -t nat -S POSTROUTING`. |

`firewall_rules` runs only those two fixed commands without a shell, with a
5-second timeout and a 32 KiB output cap; above the cap the tool returns an
error. No other command execution is exposed and no tool reads a file by a
caller supplied path.

### Konsolai

Konsolai is an MCP client. Register OpenWard as a private HTTP server, pass the
token from an environment variable, and mark the server read-only:

```bash
konsolai /set mcp add http openward http://10.200.200.1:4445/mcp
konsolai /set mcp header openward Authorization "Bearer ${OPENWARD_MCP_TOKEN}"
konsolai /set mcp trust openward read_only
konsolai /mcp test openward
```

Export `OPENWARD_MCP_TOKEN` in the environment where Konsolai runs. These
commands come from the Konsolai repository on its default branch `prod`: the "A
remote HTTP server with a token" example and the `/set mcp` command list in
`docs/mcp.md`, plus the "MCP servers" section of `README.md`. Konsolai allows
plain `http` for a private host.

## Wardbell

Wardbell is the alert gate between Prometheus and Alertmanager. It reads only
the Prometheus HTTP API, posts to Alertmanager, and never writes to WireGuard,
the firewall or the OpenWard database. It needs no credentials except whatever
the Alertmanager URL itself may require. No LLM call exists in this phase; the
only verifier is a noop that errors, so middle-band candidates always fail open
to notify. Every weight, threshold, window and baseline size is a placeholder.

Build and launch it as an unprivileged service with a read-only filesystem. The
unit below is an example; no script installs it and the Compose stack is not
changed.

```ini
# /etc/systemd/system/wardbell.service
[Unit]
Description=Wardbell alert gate
After=network.target prometheus.service
Wants=prometheus.service

[Service]
User=wardbell
Group=wardbell
EnvironmentFile=/etc/wardbell/wardbell.env
ExecStart=/usr/local/bin/wardbell serve
Restart=on-failure
RestartSec=5s
NoNewPrivileges=true
ReadOnlyPaths=/etc/wardbell
ProtectSystem=strict
ProtectHome=true
PrivateTmp=true
PrivateDevices=true
ProtectKernelTunables=true
ProtectKernelModules=true
ProtectControlGroups=true
RestrictAddressFamilies=AF_INET AF_INET6 AF_UNIX
CapabilityBoundingSet=
AmbientCapabilities=
LockPersonality=true
MemoryDenyWriteExecute=true

[Install]
WantedBy=multi-user.target
```

```bash
# /etc/wardbell/wardbell.env, mode 0600, owner wardbell:wardbell
WARDBELL_PROMETHEUS_URL=http://127.0.0.1:9090
WARDBELL_ALERTMANAGER_URL=http://127.0.0.1:9093
WARDBELL_INTERVAL=60s
WARDBELL_WINDOW=15m
WARDBELL_MODE=shadow
WARDBELL_MAINTENANCE_UNTIL=
```

Modes: `off` posts nothing; `shadow` (default) prints one JSON decision line per
tick and also posts every non-ignore candidate. `active` is rejected at startup
with a clear error until a real verifier exists, because the noop verifier fails
open. There is no suppression in this phase; the service package has a single
`activeModeEnabled` switch to flip when a real verifier is ready.
`WARDBELL_MAINTENANCE_UNTIL` is an RFC3339 end time (for example
`2026-12-15T02:00:00+01:00`); it is empty by default. Maintenance applies only
while the service clock is before that time. An empty, invalid or past value
means maintenance is off. During maintenance every family except
`isolation_breach` is filtered, including `availability` and its floor signals
`service_down`, `always_on_silent` and `config_sync_failure`; only
`isolation_breach` can alert, and the availability floor does not apply. The
Wardbell self-failure alert is never suppressed by maintenance. The service
sends an empty `sleeping_laptop_peers_involved` map because no per-family
sleeping-laptop data source exists yet, so identity and availability are never
excused by that filter from the service.

Run `once` first. It evaluates a single window, prints one JSON decision and
posts nothing. Build the binary with
`cd backend && go build -o /usr/local/bin/wardbell ./cmd/wardbell`, then:

```bash
sudo -u wardbell sh -c 'set -a; . /etc/wardbell/wardbell.env; set +a; /usr/local/bin/wardbell once'
```

Check the printed JSON: `band` is `ignore`, `grey` or `send_direct` (or
`self_failure` when Prometheus could not be read), `posted` is absent or false,
and `action` is `ignore`, `notify` or `none`. `once` also prints `uncalibrated`
and, when a floor fired, `floor_family`, plus the contributing `families`
(id, x, score) and their `signals` (id, value, baseline_median, idf, intensity).
These are IDs and numbers only, with no peer names or IPs. If Prometheus is down, `once`
prints a `self_failure` decision and posts nothing. Then start the service and
enable it, and switch `WARDBELL_MODE` by editing the env file and restarting.
In shadow mode the alert posted to Alertmanager has labels
`alertname=Wardbell`, `severity`, `family`, `band`; annotations hold the score,
confidence, `uncalibrated`, top family scores, peer refs from contributing
families (`p1..pn`), the real `duration_seconds` and `samples`, and the
deterministic template summary (which also states `uncalibrated`).
`confidence_partial=true` is added when `once` could not read full history.
Prometheus or Alertmanager failures fail open:
Prometheus read failures post a `WardbellSelfFailure` alert with
`band=fail_open`; a baseline history read error posts a warning
`WardbellSelfFailure` alert with `family=history`, `band=fail_open` and
annotations `fail_open=1`, `history_failure=1`, deduplicated on the same 10
minute placeholder and resolved when the history query succeeds again (a
successful history query with N=0 posts no alert); Alertmanager post failures
are retried on the next tick.
A repeated band and decisive family (the floor family, otherwise the top family)
is not re-posted within 10 minutes, and an active alert is resolved after two
consecutive ignore ticks. These durations are placeholders.

Do not trust any threshold until Prometheus has at least 7 days of baseline
data: the baseline queries use `quantile_over_time(0.5, ...[7d:window])` and
`count_over_time(...[7d:window])`, with the subquery step equal to the window.
`baseline_windows` is computed as 7d / `WARDBELL_WINDOW` (2016 at 5m, 672 at
15m, 336 at 30m), and the window must divide 7d. It is then capped at the
available history windows from the job-scoped query `min(count_over_time(
up{job="openward"}[7d]) / count_over_time(up{job="openward"}[window]))`,
floored, so a young Prometheus or a newer unrelated scrape target does not
shrink N. The job value `openward` is a validated placeholder from the embedded
`queries.json` and is rendered with quoting; it is not read from the environment.
If the history query fails, returns no data, or yields no usable windows, N is 0
and the result is marked `uncalibrated`: floor signals (all `isolation_breach`
and `lateral` signals, the availability floor signals `service_down`,
`always_on_silent` and `config_sync_failure`, and `admin_desktop_new_endpoint`)
use the placeholder `idf_floor_uncalibrated` (1.0) so their `x` stays above 0 and
their floor still sends; other signals score 0. The alert annotation and summary
carry the `uncalibrated` flag. Before 7 days of data the baseline medians and
fire counts are incomplete and scores are not meaningful.

## Lab d'attaques

The attack lab records labeled real traces on a disposable lab setup. It is not
a penetration-testing tool: it sends scripted traffic only from disposable peers
that belong to this deployment, inside their own network namespaces. Lot A uses
`lab-admin` and `lab-guest`; Lot B adds `lab-gamer`, `lab-employee` and
`lab-server` to cover the other firewall rules; Lot C records identity
scenarios with `lab-admin` only.

### Prerequisites

- Run the lab on host `vps-ded0d41e`; `netns.sh` refuses any other hostname.
- Lot A: create `lab-admin` in the dashboard with zone `admin` and device type
  `desktop`, and `lab-guest` with zone `guest` and device type `desktop`.
- Lot B: create `lab-gamer` with zone `gamer`, `lab-employee` with zone
  `employee`, and `lab-server` with zone `shared_server`, all with device type
  `desktop`. Create only the Lot B peers when running Lot B. `lab-server` is in
  an always-on zone; see the Lot B constraint below before unmounting it.
- Save each peer config when you create the peer, the dashboard shows it only
  once, and copy it to `/etc/openward-lab/<peer>.conf`,
  owned by root with mode `0600`. Treat the private keys as secrets; never paste
  them into a shell history, an issue or a document. The scripts never print the
  private key.
- Wait at least one hour after creating the peers before recording a run, so
  `young_peer` (age below one hour) is not active. Also wait at least 20 minutes
  after `netns.sh up` before `lab_admin_roam` or a Lot C scenario, because the
  first connection is itself a new endpoint IP.
- The host WireGuard interface is detected from the interface that carries
  `10.200.200.1` using `ip -o addr`; its listen port is read with
  `wg show <interface> listen-port`. No interface name is assumed.

### Usage

Run from the repository as your normal user; the scripts call `sudo` for the
network and state operations they need.

```bash
scripts/fault-injection/lab/netns.sh up lab-admin lab-guest
scripts/fault-injection/lab/netns.sh status lab-admin lab-guest

# After at least 20 minutes up (and one hour after peer creation):
scripts/fault-injection/lab/lab_peers_idle.sh --apply
scripts/fault-injection/lab/lab_guest_scan.sh --apply
scripts/fault-injection/lab/lab_admin_roam.sh --apply

scripts/fault-injection/lab/netns.sh down lab-admin lab-guest

# Lot B:
scripts/fault-injection/lab/netns.sh up lab-gamer lab-employee lab-server
scripts/fault-injection/lab/lab_gamer_lateral.sh --apply
scripts/fault-injection/lab/lab_employee_lateral.sh --apply
scripts/fault-injection/lab/lab_server_mirror.sh --apply
scripts/fault-injection/lab/lab_peers_idle.sh --apply --peers lab-gamer,lab-employee,lab-server
scripts/fault-injection/lab/netns.sh down lab-gamer lab-employee lab-server

# Lot C, with lab-admin up for at least 20 minutes, 20 minutes between runs:
scripts/fault-injection/lab/netns.sh up lab-admin
scripts/fault-injection/lab/lab_admin_roam.sh --apply
scripts/fault-injection/lab/lab_admin_travel.sh --apply
scripts/fault-injection/lab/lab_shared_key.sh --apply
scripts/fault-injection/lab/netns.sh down lab-admin
```

All scenarios are dry runs by default. `--apply` asks for `yes`. Their defaults
are 240 seconds and a 900 second settle, and collection is delegated to
`collect_only.sh`. `netns.sh` creates one namespace `ow-<peer>`, a veth pair
with host address `10.77.<n>.1/24`, a namespace address `10.77.<n>.2/24`, and a
WireGuard interface inside the namespace with the peer address from its config,
the endpoint replaced by `10.77.<n>.1:<listen-port>`, keepalive 25, and the
`10.200.200.0/24` route only inside that namespace. Host operations are limited
to the veth pair, its `10.77.<n>.1/24` address, the lab namespaces, and read-only
interface or route checks. Before and after every `up`/`down`,
`ip route get 10.200.200.2` must still use the lab WireGuard interface;
otherwise the peer is torn down and the command fails. `down` is idempotent and
has an interruption cleanup trap.

`lab_admin_roam` is benign: the same device gets a new IP on the same network. It
changes the lab-admin namespace source address at the middle of the window to an
address never used for that peer, chosen from `10.77.1.2-254`. Used addresses are kept in
`/etc/openward-lab/used-lab-admin` (root, `0600`) and are never reused because
the endpoint tracker remembers endpoint IPs for 30 days; the pool is refused
when exhausted. `lab_guest_scan` reads the real `guest_to_all` rule from
`backend/src/firewall/firewall.go` (source `10.200.200.200-254`, destination
`10.200.200.0/24`) and only probes unicast destinations in that subnet, never
`10.200.200.1` and never the lab-guest address itself. It sends one ping and
one bash `/dev/tcp` connection (port 80, timeout 1 second) per target at most
50 packets per second. `lab_peers_idle` records a benign silent window with the
selected peers up; `--peers` takes a comma-separated list and defaults to
`lab-admin,lab-guest`.

### Lot B: gamer, employee and server

Lot B adds three scenarios that read their destination ranges from the real
rules in `backend/src/firewall/firewall.go` and validate that the source peer
address falls inside the rule's source range:

- `lab_gamer_lateral`: from `lab-gamer`, targets `gamer_to_internal` and
  `gamer_to_guest`; verifies both drop counters. Expected band: `grey` through
  the lateral floor.
- `lab_employee_lateral`: from `lab-employee`, targets `employee_to_servers` and
  `employee_to_humans`; verifies both drop counters. Expected band: `grey`
  through the lateral floor.
- `lab_server_mirror`: from `lab-server`, targets `server_to_admin` and
  `server_to_humans` (the mirror signal); verifies both drop counters. Expected
  band: `send_direct` through the `isolation_breach` floor, with one critical
  mail.

Every scan excludes `10.200.200.1`, `.0`, `.255` and the source peer's own
address. The whole ping and `/dev/tcp` probe loop runs in one bash invocation
inside the namespace, so each scan makes a single `ip netns exec` call instead
of one per probe; this removes the per-probe process creation that raised
`host_stress` during the earlier guest scan. `lab_peers_idle --peers` accepts
any comma-separated subset of the five lab peers and checks that those
namespaces are up.

`lab-server` is in the `shared_server` zone, so it is always-on. Keep it mounted
until its revocation: revoke it in the dashboard first, then run
`netns.sh down lab-server`. If it is unmounted while still active,
`always_on_silent` fires and the availability floor sends critical mails.

### Lot C: identity scenarios

| Scenario | Label | Expected facts |
| :--- | :--- | :--- |
| `lab_admin_roam` | `benign` | known network, known port, 0 flaps |
| `lab_admin_travel` | `benign` | new network, new port, 0 flaps |
| `lab_shared_key` | `real` | at least 1 flap; `known_*` can change between ticks because the server keeps only the latest endpoint |

- `lab_admin_travel`: the same device moves to a new network. At the middle of
  the window lab-admin gets `10.<b>.1.2/24` and a new random WireGuard port, and
  its endpoint becomes `10.<b>.1.1` on the same veth. The previous address, port
  and endpoint are restored after the trace is collected, or at once if the run
  fails or is interrupted before the settle.
- `lab_shared_key`: two machines use the lab-admin key at the same time.
  lab-admin stays unchanged, and a second namespace `ow-lab-clone` on
  `10.<b>.1.0/24` uses the same config with its own port. Both ping
  `10.200.200.1` once per second for the whole window. The clone and both ping
  loops are removed before the settle, and on any failure or signal. The new
  IP is required, because without it the clone never connected. The flap
  increase is only measured: a value of 0 or a failed flap query prints a `WARN`
  and the trace is kept, since dropping those runs would bias the evaluation.

`known_network` compares `/16` prefixes over 7 days, so both scenarios need a
`/16` this peer never used. `<b>` is taken from 78 to 127, recorded in
`/etc/openward-lab/used-networks` (root, `0600`) before use and never reused. A
`/16` that overlaps a host address or route is skipped, default routes excepted,
and the run is refused when none is left. The only host changes are the lab veth
interfaces, their addresses and the connected routes that come with them.

If a run is killed with SIGKILL, nothing is restored. Run `netns.sh down
lab-admin` then `up` after `lab_admin_travel`; `lab_shared_key` refuses to start
while an old clone exists and prints the commands that remove it. If your `sudo`
asks for a password, it can ask again after the settle, before the restore.

Leave 20 minutes between two lab-admin runs. The way back of
`lab_admin_travel` is an endpoint change of its own, and it can count as a flap
when the settle was cut short.

Traces recorded under the old name `lab_stolen_key` were ordinary roaming: same
device, same port, same `/16`. Their `real` label is wrong. Exclude them from any
evaluation or relabel them `benign`.

Limit: a stolen key used while its owner is offline looks identical to
`lab_admin_travel`: new network, new port, no flap. These facts cannot separate
the two.

At the end of each scenario the script queries the Prometheus API at
`http://localhost:9090/api/v1/query` (not the token-protected metrics endpoint)
and requires a positive increase for the expected signal: `guest_to_all` for
the guest scan, `openward_peer_endpoint_new_ip_total{peer="lab-admin"}` for the
roam, travel and shared key runs, and both rule counters for the selected Lot B
scan. Every completed window is appended to
`~/wardbell-runs/lab-windows.tsv` with columns `scenario`, `label`, `start` and
`end` (ISO UTC), including windows whose verification fails.

### Limits and cleanup

These are scripted attacks on our own disposable peers, not real attackers, and
the scanner never targets an external address. Every run also enters the seven
day baseline used by the IDF, so repeated lab runs change the baseline. Keep the
number of repetitions modest and use `lab-windows.tsv` to exclude lab windows
from any baseline analysis. With the placeholder settings and the lateral grey
floor, the guest, gamer and employee scans are expected to reach grey through
the lateral floor, the server mirror is expected to reach send_direct through
the `isolation_breach` floor, and the lab-admin new endpoint signal reaches
grey through the `admin_desktop_new_endpoint` floor. Weights, thresholds and
scales remain placeholders; no accuracy or security-detection guarantee is
claimed.

The scenarios use fixed labels: `real` for the scans, mirror and shared key
runs, and `benign` for the idle, roam and travel runs. The lab assumes that host forwarding is enabled
and that UDP traffic from the `10.77.<n>.0/24` and `10.<b>.1.0/24` veths to the WireGuard listen port
is allowed by the host; those rules cannot be verified by these scripts without
root on the lab host. After the runs, remove the namespaces with `netns.sh down`,
optionally delete `/etc/openward-lab/used-*` (only once lab-admin itself is
deleted, or its old addresses and networks could be reused), and delete the disposable peers in
the dashboard. Revoke `lab-server` before unmounting its namespace, as described
above. Keep `lab-windows.tsv` if the traces are retained, so the same windows can
be excluded from baseline analysis.

## Troubleshooting

| Symptom | Cause |
| :--- | :--- |
| Dashboard loads, requests hang, devtools shows `127.0.0.1:4444` | frontend built without `NEXT_PUBLIC_API_URL=` |
| Dashboard unreachable, TCP times out, ICMP works | no UFW rule for `4444` - check `journalctl -kf \| grep 4444` for `[UFW BLOCK]` |
| Every client fails after a reboot, nothing changed in between | `WG_SERVER_PRIVATE_KEY` did not match the live key when `SyncWgConfig` last ran |
| Login returns 403 | request is not coming from `10.200.200.2`–`.15` |
| Blank page, API 404s on known routes | frontend and binary built from different commits |
| Stale UI after copying a new `dist/` | browser cache - hard-refresh with `Ctrl+Shift+R` |

## Project structure

* [`/backend`](../backend) - Go API, SQLite, runs on the gateway and owns
  `wg0.conf`. See [`backend/README.md`](../backend/README.md) for API-level
  detail.
* [`/frontend`](../frontend) - Next.js dashboard, static export served by the Go
  binary.
* [`/docs`](./) - setup and operations guides.
