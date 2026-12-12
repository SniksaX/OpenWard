# Observability

Prometheus, Alertmanager and Grafana run next to OpenWard on the gateway. All
three bind loopback only, so nothing is reachable from the LAN or the internet.

The stack is optional. OpenWard works without it; the dashboard API on `:4444`
and the MCP server are independent of it.

## Prerequisites

- Docker and Docker Compose v2 installed on the gateway.
- `envsubst` from gettext on the host (used by the render and check scripts).
- A filled Alertmanager environment file and a rendered Alertmanager config
  (the bootstrap script below prints both steps).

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

Fill the Alertmanager values and render the config:

```bash
cp observability/.env.observability.example observability/.env.observability
# edit the placeholders from your provider documentation
./scripts/render-alertmanager.sh
```

The rendered `observability/alertmanager/alertmanager.yml` is ignored by git.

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
listeners on their expected addresses (Grafana on the configured `GRAFANA_BIND`,
Prometheus and Alertmanager on `127.0.0.1`), Prometheus and Alertmanager
readiness, the Grafana database, and the `up{job="openward"}` query. That last
query is a WARN, not a FAIL, when OpenWard is down.

`scripts/observability.sh` is a thin wrapper around Compose. It reads the
observability env file without sourcing it, validates `GRAFANA_BIND`, and runs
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

Re-run `./scripts/render-alertmanager.sh` after the upgrade; it now writes mode
0644, so the manual `chmod 644` is no longer needed.

Uninstall and delete the named volumes:

```bash
docker compose -f docker-compose.observability.yml down -v
```

## Reach Grafana over the VPN

By default Grafana binds `127.0.0.1` only. To open it on the VPN gateway address
for admin peers, opt in explicitly.

1. Set the bind address in `observability/.env.observability`:

```bash
GRAFANA_BIND=10.200.200.1
```

2. Add the firewall rule. This is the only ufw rule this guide adds for the
   Grafana VPN bind. Check `sudo ufw status numbered` first and adjust the
   source range if your admin range differs.

```bash
sudo ufw allow in on wg0 from 10.200.200.0/28 to 10.200.200.1 port 3000 proto tcp
```

3. Restart the stack with the wrapper and check it:

```bash
scripts/observability.sh up
scripts/observability.sh ps
bash scripts/observability-init.sh --check-running
```

Then open `http://10.200.200.1:3000` from an admin peer connected to the VPN.

What this exposes: the Grafana login page on the VPN address, reachable from the
admin range only if the ufw rule is scoped that way. Without the rule the ufw
default policy decides. Guests and other zones can still reach the gateway
itself, so the ufw source scope is the control, not the bind address.

Boot order: `wg0` may not exist when Docker starts Grafana. The bind then fails
with `cannot assign requested address` and `restart: unless-stopped` retries
until `wg0` is up. Optionally make Docker wait for WireGuard with a systemd
drop-in. This is text only and no script applies it; check the interface and
unit name on the host first.

```ini
# /etc/systemd/system/docker.service.d/after-wg.conf
[Unit]
After=wg-quick@<interface>.service
```

From a single admin peer you cannot verify that guests or other zones are
blocked. That needs a peer in another zone.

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

With the default `GRAFANA_BIND=127.0.0.1`, only loopback listeners:

```bash
ss -ltn | grep -E ':(3000|9090|9093|9094)\b'
```

Every line must start with `127.0.0.1`, and there must be no `9094` line (the
Alertmanager cluster listener is disabled). With `GRAFANA_BIND=10.200.200.1`,
the port 3000 listener is on `10.200.200.1`; ports 9090 and 9093 stay loopback.

Prometheus target up:

```bash
curl -s http://127.0.0.1:9090/api/v1/targets | grep -o '"health":"up"'
```

Expected output: `"health":"up"`.

## Troubleshooting

| Symptom | Fix |
|---|---|
| Every container exits with `exec /bin/prometheus: operation not permitted` (same for alertmanager and grafana) | v0.7.0 set `no-new-privileges`, which made container exec fail on the target host (Docker 29.10.0, kernel 7.0.0-31-generic; the cause was not determined). v0.7.1 removes it. If you edited the Compose file, run `git checkout docker-compose.observability.yml` before `git merge --ff-only v0.7.1`. |
| Alertmanager restarts with `open /etc/alertmanager/alertmanager.yml: permission denied` | The v0.7.0 renderer wrote the file mode 0600. Re-run `./scripts/render-alertmanager.sh`; it now writes 0644. A manual `chmod 644` is no longer needed. |
| `observability-init.sh --check` prints OK but nothing is running | That check is pre-start only. After starting the stack, run `bash scripts/observability-init.sh --check-running`. |
| A stack port is already in use | Stop the existing stack or process before starting another. `scripts/smoke-observability.sh` refuses to run when 3000, 9090, 9093 or 9094 is listening. |
| Grafana restarts with `cannot assign requested address` | `wg0` was not up when Grafana started. The bind retries until it exists; see Reach Grafana over the VPN for the optional boot-order drop-in. |

## Security notes

- Every listener binds `127.0.0.1` by default; Grafana can bind `10.200.200.1`
  only through the documented `GRAFANA_BIND` opt-in and its ufw rule. Use an SSH
  tunnel for the default Grafana access. Do not publish these ports on the public
  IP.
- The secrets directory is root-owned and mode `0700`. Each secret is
  bind-mounted as a single file and owned by its container user with mode
  `0400`, so a container can read only its own file. The repository only
  contains placeholders and an example file.
- Email contains alert labels and annotations only. No raw logs, no peer private
  keys, no preshared keys, and no client configs are sent.

## Known limits

- Alert thresholds are placeholders. Calibrate them from recorded traces in
  v0.8.0; every placeholder threshold is commented in the rules file.
- The endpoint signal is noisy for roaming peers (laptops and phones change
  networks), so expect genuine endpoint change alerts from those peers.
- Firewall counters reset when the tunnel is restarted, because `wg-quick`
  recreates the rules. Prometheus treats the reset as a counter reset.
- Image tags in the Compose file are pinned but their existence is not verified
  here; adjust `PROMETHEUS_IMAGE`, `ALERTMANAGER_IMAGE` and `GRAFANA_IMAGE` if a
  tag is unavailable.
