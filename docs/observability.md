# Observability

Prometheus, Alertmanager and Grafana run next to OpenWard on the gateway. All
three bind loopback only, so nothing is reachable from the LAN or the internet.

The stack is optional. OpenWard works without it; the dashboard API on `:4444`
and the MCP server are independent of it.

## Prerequisites

- Docker and Docker Compose v2 installed on the gateway.
- `envsubst` from gettext on the host (used by the render and check scripts).
- `METRICS_TOKEN` set in `/etc/openward.env` to at least 32 characters, then
  restart OpenWard:

```bash
openssl rand -hex 32
# Set the output as METRICS_TOKEN in /etc/openward.env, then:
sudo systemctl restart openward
```

- A rendered Alertmanager config (see below).

## Secrets

Secrets are files under `observability/secrets`, mounted read-only into the
containers. The directory is ignored by git. Create the files with `umask 077`,
owner 65534 (nobody, prometheus and alertmanager) or 472 (grafana), and mode
0400:

```bash
umask 077
mkdir -p observability/secrets

token="$(openssl rand -hex 32)"
printf '%s' "$token" > observability/secrets/metrics_token
printf '%s' '<smtp-password>' > observability/secrets/smtp_password
printf '%s' "$(openssl rand -base64 24)" > observability/secrets/grafana_admin_password

sudo chown 65534:65534 observability/secrets/metrics_token observability/secrets/smtp_password
sudo chown 472:472 observability/secrets/grafana_admin_password
chmod 0400 observability/secrets/*
```

Use the same `token` value as `METRICS_TOKEN` in `/etc/openward.env`. The
`<smtp-password>` placeholder is the SMTP password from your provider.

Copy the Alertmanager environment file, fill the placeholders from your
provider documentation, and render it:

```bash
cp observability/.env.observability.example observability/.env.observability
# edit observability/.env.observability
./scripts/render-alertmanager.sh
```

The rendered `observability/alertmanager/alertmanager.yml` is ignored by git.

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
curl -fsS -H "Authorization: Bearer $(cat observability/secrets/metrics_token)" \
  http://127.0.0.1:4444/metrics \
  | grep -E '^openward_firewall_(rules_matched|scrape_success)'
```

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
- The metrics token and SMTP password are files owned by the container users and
  mode `0400`. The repository only contains placeholders and an example file.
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
