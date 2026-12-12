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

Upgrade the images by changing `PROMETHEUS_IMAGE`, `ALERTMANAGER_IMAGE` or
`GRAFANA_IMAGE` in the environment, then:

```bash
docker compose -f docker-compose.observability.yml pull
docker compose -f docker-compose.observability.yml up -d
```

Uninstall and delete the named volumes:

```bash
docker compose -f docker-compose.observability.yml down -v
```

## Test email delivery

Send one test alert through Alertmanager and confirm an email arrives:

```bash
curl -fsS -X POST http://127.0.0.1:9093/api/v2/alerts -H 'Content-Type: application/json' -d '[{"labels":{"alertname":"OpenWardTestEmail","severity":"warning"},"annotations":{"summary":"Test alert, safe to ignore"}}]'
```

Expected: no output and exit 0, and an email arrives within about one minute
(`group_wait` is 30 seconds). If it does not arrive, check the Alertmanager
container logs with `docker logs`.

## Grafana

Open an SSH tunnel over the VPN and browse to the loopback address:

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

Only loopback listeners:

```bash
ss -ltn | grep -E ':(3000|9090|9093|9094)\b'
```

Every line must start with `127.0.0.1`, and there must be no `9094` line (the
Alertmanager cluster listener is disabled).

Prometheus target up:

```bash
curl -s http://127.0.0.1:9090/api/v1/targets | grep -o '"health":"up"'
```

Expected output: `"health":"up"`.

## Security notes

- Every listener binds `127.0.0.1`; use an SSH tunnel for Grafana. Do not publish
  these ports on the VPN address or the public IP.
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
