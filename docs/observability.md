# Observability

By default Prometheus, Alertmanager and Grafana run next to OpenWard on the
gateway. All three bind loopback only, so nothing is reachable from the LAN or
the internet. The stack can instead run on another host that is a WireGuard
peer; see "Run observability on another host" below.

The stack is optional. OpenWard works without it; the dashboard API on `:4444`
and the MCP server are independent of it.

## Prerequisites

- Docker and Docker Compose v2 installed on the gateway.
- `envsubst` from gettext on the host (used by the render and check scripts).
- A filled observability environment file and rendered Alertmanager and
  Prometheus configs (the bootstrap script below prints the steps).

## Secrets

Run the bootstrap script from the repository root. It generates the metrics
token and the Grafana admin password, prompts once for the SMTP password,
writes the three files under `observability/secrets` with the container owners
and mode 0400, keeps the directory root-owned and mode 0700, and prints the
next steps. It never prints a secret and never overwrites an existing file:

```bash
./scripts/observability-init.sh
```

The script prints the exact `sudo sh -c` command that appends `METRICS_TOKEN` to
`/etc/openward.env` without echoing the token, plus the restart, render and
compose commands. Run those steps in order. Ownership changes need `sudo` when
you are not root; `OBS_SKIP_CHOWN=1` skips them and is for tests only.

`OBS_SECRETS_DIR` overrides the secrets location. It defaults to
`observability/secrets`; set it only when the directory lives elsewhere, for
example on an encrypted mount. The init script and the Compose file both read
it, so use the same value for both.

Fill the observability env file and render the configs:

```bash
cp observability/.env.observability.example observability/.env.observability
# edit the placeholders from your provider documentation; review
# OPENWARD_METRICS_TARGET (default 127.0.0.1:4444) and OBS_VPN_BIND
./scripts/render-alertmanager.sh
./scripts/render-prometheus.sh
```

The rendered `observability/alertmanager/alertmanager.yml` and
`observability/prometheus/prometheus.yml` are ignored by git. Re-run
`./scripts/render-prometheus.sh` after changing `OPENWARD_METRICS_TARGET`, and
restart Prometheus so it reads the new file. Re-run both renderers after
changing the env file.

Check the installation without changing anything:

```bash
./scripts/observability-init.sh --check
```

`--check` verifies the files exist with the right owners and modes, that the
token is at least 32 bytes, and that nothing from the stack listens on a
non-loopback address. It prints `OK` or the exact problem.

## Start, stop, upgrade, uninstall

```bash
docker compose -f docker-compose.observability.yml up -d
docker compose -f docker-compose.observability.yml ps
docker compose -f docker-compose.observability.yml stop
docker compose -f docker-compose.observability.yml down
```

After starting, run the runtime check:

```bash
bash scripts/observability-init.sh --check-running
```

It prints PASS or FAIL per item and exits non-zero on any FAIL: running services,
listeners on their expected addresses (`127.0.0.1` by default, plus the
`OBS_VPN_BIND` address when it is set), Prometheus and Alertmanager readiness,
the Grafana database, and the `up{job="openward"}` query. That last query is a
WARN, not a FAIL, when OpenWard is down.

`scripts/observability.sh` is a thin wrapper around Compose. It reads the
observability env file without sourcing it, validates `OBS_VPN_BIND`, adds the
VPN override file when that variable is set, and runs
`docker compose -p openward-observability -f docker-compose.observability.yml`
with `--env-file observability/.env.observability` when that file exists.

Upgrade the images by changing `PROMETHEUS_IMAGE`, `ALERTMANAGER_IMAGE` or
`GRAFANA_IMAGE` in the environment, then:

```bash
docker compose -f docker-compose.observability.yml pull
docker compose -f docker-compose.observability.yml up -d
```

If you deployed v0.7.0 and edited `docker-compose.observability.yml` by hand,
restore it before upgrading:

```bash
git checkout docker-compose.observability.yml
git merge --ff-only v0.7.1
```

Re-run `./scripts/render-alertmanager.sh` and `./scripts/render-prometheus.sh`
after the upgrade; they now write mode 0644. If you re-render while the stack is
running, restart the container whose config file changed: both renderers use a
temporary file and `mv`, so the bind mount keeps pointing at the old inode:

```bash
docker compose -f docker-compose.observability.yml restart alertmanager prometheus
```

### Upgrading

1. Update the checkout with `git pull --ff-only` or merge the release branch.
2. Render both configs BEFORE restarting any container:

```bash
./scripts/render-alertmanager.sh
./scripts/render-prometheus.sh
```

`observability/prometheus/prometheus.yml` is no longer tracked by git. If
Prometheus is restarted while that file is missing, the bind mount points to a
missing file and the container will not start. `bash
scripts/observability-init.sh --check` reports the missing file clearly when
Prometheus is running; it never restarts anything.
3. Restart only the containers whose rendered config changed. Both renderers
   write a temporary file and then `mv`, so a running container keeps the old
   inode until it is restarted:

```bash
docker compose -f docker-compose.observability.yml restart prometheus alertmanager
```

4. Confirm the result with `bash scripts/observability-init.sh --check-running`.

Uninstall and delete the named volumes:

```bash
docker compose -f docker-compose.observability.yml down -v
```

## Reach the dashboards over the VPN

By default all three UIs bind `127.0.0.1` only. To expose Grafana (port 3000),
Prometheus (port 9090) and Alertmanager (port 9093) on a tunnel address for
admin peers, opt in explicitly. `OBS_VPN_BIND` accepts an address in
`127.0.0.0/8`, the gateway address `10.200.200.1`, or another
`10.200.200.0/24` address that exists on a local interface (for example a
monitor host's own tunnel address).

1. Set the bind in `observability/.env.observability`:

```bash
OBS_VPN_BIND=10.200.200.1
```

2. Add the firewall rules. This is the only place in this guide with ufw rules
   for the three UIs. Check `sudo ufw status numbered` first and adjust the
   source range if your admin range differs.

```bash
sudo ufw allow in on wg0 from 10.200.200.0/28 to 10.200.200.1 port 3000 proto tcp
sudo ufw allow in on wg0 from 10.200.200.0/28 to 10.200.200.1 port 9090 proto tcp
sudo ufw allow in on wg0 from 10.200.200.0/28 to 10.200.200.1 port 9093 proto tcp
```

3. Restart the stack with the wrapper and check it:

```bash
scripts/observability.sh up
scripts/observability.sh ps
bash scripts/observability-init.sh --check-running
```

Then open `http://10.200.200.1:3000`, `http://10.200.200.1:9090` and
`http://10.200.200.1:9093` from an admin peer connected to the VPN.

Host networking: Docker does not publish these ports, they are process sockets on
the host, so the ufw INPUT rules above apply. Prometheus and Alertmanager have no
login; only the admin-range ufw rule protects them, and anyone who can reach
Alertmanager can create silences. Grafana has its own login. Guests and other
zones are not blocked by the bind address, only by the ufw source scope. From a
single admin peer you cannot verify that guests or other zones are blocked; that
needs a peer in another zone.

Boot order: if `wg0` is not up when Docker starts the containers, the bind to
`10.200.200.1` fails and the process exits. `restart: unless-stopped` retries
until `wg0` exists. During that time Prometheus and Alertmanager do not run, so
no alert email is sent.

Optional mitigations, text only and applied by no script. Verify them on the host
first.

a. Make Docker wait for WireGuard with a systemd drop-in (check the interface and
   unit name):

```ini
# /etc/systemd/system/docker.service.d/after-wg.conf
[Unit]
After=wg-quick@<interface>.service
```

b. Allow binding before the address exists with the host-wide kernel setting
   `net.ipv4.ip_nonlocal_bind=1` in a file under `/etc/sysctl.d/`. This lets any
   process bind addresses that are not assigned to the host, so it is the
   owner's decision:

```ini
# /etc/sysctl.d/90-openward-nonlocal-bind.conf
net.ipv4.ip_nonlocal_bind=1
```

## Test email delivery

Send one test alert through Alertmanager and confirm an email arrives:

```bash
curl -fsS -X POST http://127.0.0.1:9093/api/v2/alerts -H 'Content-Type: application/json' -d '[{"labels":{"alertname":"OpenWardTestEmail","severity":"warning"},"annotations":{"summary":"Test alert, safe to ignore"}}]'
```

Expected: no output and exit 0, and an email arrives within about one minute
(`group_wait` is 30 seconds). If it does not arrive, check the Alertmanager
container logs with `docker logs`.

After the test alert, confirm the delivery counters:

```bash
curl -s http://127.0.0.1:9093/metrics | grep -E '^alertmanager_notifications(_failed)?_total\{integration="email"'
```

Expected on a working delivery (values observed on the real server):

```
alertmanager_notifications_total{integration="email"} 1
alertmanager_notifications_failed_total{integration="email"} 0
```

## Alert routing

The rendered Alertmanager route keeps `email` as the default receiver and
evaluates these sub-routes in order; first match wins and no route continues:

| Sub-route matcher | Receiver | Grouping and resolved | Examples |
|---|---|---|---|
| `alertname=~"Wardbell.*"` | email | root grouping, `send_resolved: true` | `Wardbell`, `WardbellSelfFailure` |
| `severity="critical"` | email | root grouping, `send_resolved: true` | critical `OpenWardServiceDown` |
| `signal="spike"` | `null` | no configuration | `OpenWardTrafficSpike` |
| `severity="info"` | email-digest | `group_by: [alertname]`, `group_wait: 10m`, `group_interval: 6h`, `repeat_interval: 24h`, `send_resolved: false` | `OpenWardNewEndpointIP` |
| `severity="warning"` | email-noresolve | root grouping, `send_resolved: false` | `OpenWardEndpointFlap`, `OpenWardServerNewEndpoint`, host warnings |
| default | email | root grouping, `send_resolved: true` | unmatched alerts |

`email-digest` and `email-noresolve` use the same SMTP settings and `ALERT_TO`
as `email`, but do not send resolved mail. The `null` receiver has no
configuration, and nothing else is silenced. The smoke test asserts these
routes with `amtool config routes test`; if an image lacks `amtool`, it checks
the live routing config through `/api/v2/status` instead.

Trade-off: spike alone no longer sends email until Wardbell is calibrated; spike
alerts remain visible in Alertmanager and Grafana. Endpoint new-IP alerts use
the two rules below, and lateral warnings go to email-noresolve, so they do not
send resolved mail. Critical and Wardbell alerts still send directly and still
send resolved mail.

### Endpoint alert rules

| Alert | Severity | Rule | Delivery |
|---|---|---|---|
| `OpenWardEndpointFlap` | warning | `increase(openward_peer_endpoint_flaps_total[15m])`: `> 0` for non-mobile peers, `> 2.5` (at least 3 flaps) for mobile peers | email-noresolve |
| `OpenWardServerNewEndpoint` | warning | `increase(openward_peer_endpoint_new_ip_total{device_type="server"}[15m]) > 0` | email-noresolve |
| `OpenWardNewEndpointIP` | info | `increase(openward_peer_endpoint_new_ip_total{device_type=~"desktop|unknown"}[15m]) > 0` | email-digest |

There is no rule for a new IP on a mobile peer alone. Mobile peers roam between
Wi-Fi and mobile networks and routinely get a new source IP, so a new IP alone
is weak evidence and would be noisy. Mobile new IPs are still counted in
`openward_peer_endpoint_new_ip_total` and available to Wardbell. A single A-B-A
endpoint sequence triggers `OpenWardEndpointFlap` for non-mobile peers; mobile
peers need at least 3 flaps in 15 minutes, which can mean two devices share one
key. The rule uses 2.5 because `increase()` extrapolates; the threshold is a
placeholder. The trade-off is that a stolen mobile key that only moves to a new
IP, or flaps fewer than 3 times in 15 minutes without another signal, does not
page a dedicated IP rule.

None of these three rules has a `for:` clause. The counters only increment on
the intended event and the expressions already use 15 minute increase windows;
a further delay would slow short flaps and new-IP events without reducing the
event count. The flap window (10 minutes), new-IP lookback (30 days) and the
15 minute rule window are placeholders; calibrate them from recorded traces.

## Run observability on another host

The stack can run on a VM that is a WireGuard peer instead of on the gateway.
The VM is a `hidden_server` peer (for example `10.200.200.20`) with split
tunnel: full tunnel off, and only the tunnel or health routes the operator
needs. Do not send the VM's DNS to an AdGuard endpoint on the gateway; use the
VM's own resolver so the tunnel does not depend on AdGuard.

On the gateway:

1. Put the metrics token in `/etc/openward.env` (the bootstrap script already
   prints the command).
2. Add `METRICS_ALLOWED_IPS` to `/etc/openward.env`, for example
   `METRICS_ALLOWED_IPS=10.200.200.20`. The VM's tunnel IP must be in the
   `hidden_server` or `shared_server` range. The allowlist grants only the
   token-authenticated `/metrics` path; it never makes the VM an admin and never
   reaches any other route. Invalid entries are logged and skipped.
3. Restart OpenWard: `sudo systemctl restart openward`.

If the `openward` unit uses `Environment=` lines instead of an
`EnvironmentFile=`, add both values through a systemd drop-in instead of
editing the unit:

```bash
sudo systemctl edit openward
```

Add:

```ini
[Service]
Environment="METRICS_TOKEN=<the token from observability/secrets/metrics_token>"
Environment="METRICS_ALLOWED_IPS=10.200.200.20"
```

Keep the drop-in readable only by root (mode 0600), then reload systemd and
restart the service:

```bash
sudo chmod 0600 /etc/systemd/system/openward.service.d/override.conf
sudo systemctl daemon-reload
sudo systemctl restart openward
```

If the unit uses `EnvironmentFile=`, append the two values to that file
instead. Never commit the token or paste it into the repository.

On the monitor VM, install the stack and its secrets, then set in
`observability/.env.observability`:

```bash
OPENWARD_METRICS_TARGET=10.200.200.1:4444
# optional: expose the UIs on this VM's tunnel address
# OBS_VPN_BIND=10.200.200.20
```

Run `./scripts/render-prometheus.sh` and `./scripts/render-alertmanager.sh`, then
start the stack with `./scripts/observability.sh up`. Open the dashboards through
the monitor's tunnel address if `OBS_VPN_BIND` is set, otherwise use an SSH
tunnel to the VM's loopback. Alertmanager sends its mail directly from the
monitor, so the VM needs outbound SMTP; the gateway is not in the mail path.

If the gateway is down, Prometheus on the monitor reports the scrape as down
(`up{job="openward"} == 0`). That is intended: the gateway's own Prometheus and
Alertmanager cannot alert while the gateway is down, so the monitor's stack
observes the outage. Re-render and restart Prometheus and Alertmanager on the
monitor after changing their env values; see the inode note in "Start, stop,
upgrade, uninstall".

## Grafana

With the default loopback bind, open an SSH tunnel over the VPN and browse to the
loopback address. See Reach Grafana over the VPN to bind Grafana to
`10.200.200.1` instead.

```bash
ssh -N -L 3000:127.0.0.1:3000 <gateway-user>@10.200.200.1
```

Open `http://127.0.0.1:3000` and sign in as `admin` with the password in
`observability/secrets/grafana_admin_password`.

## Verify

Metrics reachable with the token from loopback:

```bash
{ printf 'header = "Authorization: Bearer '; cat observability/secrets/metrics_token; printf '"\n'; } \
  | curl -fsS -K - http://127.0.0.1:4444/metrics \
  | grep -E '^openward_firewall_(rules_matched|scrape_success)'
```

The token is passed through curl's config reader on stdin, so it does not appear
in the process list.

Expected output:

```
openward_firewall_rules_matched 7
openward_firewall_scrape_success 1
```

With the default (no `OBS_VPN_BIND`), only loopback listeners:

```bash
ss -ltn | grep -E ':(3000|9090|9093|9094)\b'
```

Every line must start with `127.0.0.1`, and there must be no `9094` line (the
Alertmanager cluster listener is disabled). With `OBS_VPN_BIND=10.200.200.1`,
Grafana is on `10.200.200.1:3000`, and Prometheus and Alertmanager listen on both
`127.0.0.1` and `10.200.200.1` for ports 9090 and 9093.

Prometheus target up:

```bash
curl -s http://127.0.0.1:9090/api/v1/targets | grep -o '"health":"up"'
```

Expected output: `"health":"up"`.

## Wardbell host metrics

The backend also exposes numeric host and WireGuard state for the future
Wardbell scorer. Mounts come from `HOST_METRICS_MOUNTS` (comma separated,
default `/`); NIC interfaces are `wg0` and `WG_EGRESS_IFACE` (default `ens3`).

| Metric | What it is for |
|---|---|
| `openward_host_memory_total_bytes`, `openward_host_memory_available_bytes`, `openward_host_swap_used_bytes` | Memory pressure context. |
| `openward_host_load1`, `openward_host_load5`, `openward_host_load15` | Load average context. |
| `openward_host_cpu_seconds_total{mode}` | CPU time for `user`, `system`, `iowait`, `idle` and `steal`; use rates. |
| `openward_host_disk_used_ratio{mount}`, `openward_host_inodes_used_ratio{mount}` | Disk and inode pressure on the allowlisted mounts. |
| `openward_host_uptime_seconds`, `openward_host_boot_time_seconds` | Uptime, and the integer `btime` from `/proc/stat` as the boot time. `openward_host_boot_time_seconds` is omitted and the host scrape success gauge is 0 when `btime` is missing or malformed. |
| `openward_host_conntrack_entries`, `openward_host_conntrack_max` | Conntrack table pressure; omitted when the conntrack files are absent. |
| `openward_host_fds_allocated`, `openward_host_fds_max` | File descriptor pressure. |
| `openward_host_nic_receive_bytes_total`, `openward_host_nic_transmit_bytes_total`, `openward_host_nic_receive_errors_total`, `openward_host_nic_transmit_errors_total`, `openward_host_nic_receive_dropped_total`, `openward_host_nic_transmit_dropped_total` | NIC counters for `wg0` and the egress interface. |
| `openward_service_up{unit}` | 1 when an allowlisted unit (`openward`, `wg-quick@wg0`, `nginx`) is active, else 0. |
| `openward_peer_always_on{peer,zone}` | 1 when the zone is `hidden_server` or `shared_server`, or the device type is `server`; 0 for desktop, mobile, laptop, admin workstations and unknown values. |
| `openward_peer_age_seconds{peer,zone}` | Seconds since the peer was created; omitted when `created_at` is missing or unparsable. |
| `openward_api_requests_denied_total{reason}`, `openward_login_failures_total` | API denials by closed reason (`admin_ip`, `unauthorized`, `forbidden`, `metrics_token`) and failed logins; no username or IP label. |
| `openward_peer_endpoint_info{peer,zone,device_type,endpoint}` | Current endpoint, value 1; omitted when the endpoint is empty. |
| `openward_peer_endpoint_changes_total{peer,zone,device_type}` | IP endpoint changes since process start; port-only rebinds are ignored. |
| `openward_peer_endpoint_new_ip_total{peer,zone,device_type}` | Endpoint IPs not seen for the peer within the placeholder 30 day SQLite lookback; first IP is not counted and restarts use persisted IPs. |
| `openward_peer_endpoint_flaps_total{peer,zone,device_type}` | A-B-A endpoint IP alternation within a placeholder 10 minute window, for every device type. |
| `openward_wg_config_sync_success`, `openward_wg_config_last_sync_timestamp_seconds` | Outcome and Unix time of the last `wg0.conf` sync attempt. |
| `openward_wg_peers_db_active`, `openward_wg_peers_kernel` | Active peers in the database and in the WireGuard kernel state, so a mismatch is visible. |
| `openward_host_scrape_success`, `openward_host_disk_scrape_success`, `openward_service_scrape_success`, `openward_wg_config_scrape_success` | Whether each new collector scraped successfully (1) or not (0). |

Prometheus recording rules `wardbell:always_on_silent` and `wardbell:young_peer`
live in `observability/prometheus/rules/openward.rules.yml` with placeholder
thresholds and promtool unit tests.

## Troubleshooting

| Symptom | Fix |
|---|---|
| Every container exits with `exec /bin/prometheus: operation not permitted` (same for alertmanager and grafana) | v0.7.0 set `no-new-privileges`, which made container exec fail on the target host (Docker 29.10.0, kernel 7.0.0-31-generic; the cause was not determined). v0.7.1 removes it. If you edited the Compose file, run `git checkout docker-compose.observability.yml` before `git merge --ff-only v0.7.1`. |
| Alertmanager restarts with `open /etc/alertmanager/alertmanager.yml: permission denied` | The v0.7.0 renderer wrote the file mode 0600. Re-run `./scripts/render-alertmanager.sh`; it now writes 0644. A manual `chmod 644` is no longer needed. |
| `observability-init.sh --check` prints OK but nothing is running | That check is pre-start only. After starting the stack, run `bash scripts/observability-init.sh --check-running`. |
| A stack port is already in use | Stop the existing stack or process before starting another. `scripts/smoke-observability.sh` refuses to run when 3000, 9090, 9093 or 9094 is listening. |
| Prometheus, Alertmanager or Grafana restarts with `cannot assign requested address` | `wg0` was not up when the container started. The bind retries until it exists; see Reach the dashboards over the VPN for the optional boot-order drop-in. |

## Security notes

- Every listener binds `127.0.0.1` by default; the three UIs can bind
  `10.200.200.1` or a local `10.200.200.0/24` tunnel address only through the
  documented `OBS_VPN_BIND` opt-in and its ufw rules. Use SSH tunnels for the
  default access. Do not publish these ports on the public IP.
- The secrets directory is root-owned and mode `0700`. Each secret is
  bind-mounted as a single file and owned by its container user with mode
  `0400`, so a container can read only its own file. The repository only
  contains placeholders and an example file.
- Email contains alert labels and annotations only. No raw logs, no peer private
  keys, no preshared keys, and no client configs are sent.

## Known limits

- Alert thresholds are placeholders. Calibrate them from recorded traces in
  v0.9.0; every placeholder threshold is commented in the rules file.
- Endpoint changes compare IP only. New mobile IPs are recorded in metrics but
  do not page on their own; A-B-A flapping pages on the first flap for
  non-mobile peers and on at least 3 flaps in 15 minutes for mobile peers.
  See Alert routing for the trade-off.
- Firewall counters reset when the tunnel is restarted, because `wg-quick`
  recreates the rules. Prometheus treats the reset as a counter reset.
- Image tags in the Compose file are pinned but their existence is not verified
  here; adjust `PROMETHEUS_IMAGE`, `ALERTMANAGER_IMAGE` and `GRAFANA_IMAGE` if a
  tag is unavailable.
