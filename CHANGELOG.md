# Changelog

All notable changes to OpenWard are documented in this file.

## 0.9.0 - 2026-12-23

### Upgrade notes

- The first start erases the device configs and private keys stored by earlier releases. This cannot be undone: export any config you still need before upgrading.
- Connected devices keep working.
- Backups made before the upgrade still contain the keys. Delete them once the upgrade is verified.
- API clients must send `public_key` to `POST /api/createPeer`.

### Added

- Wardbell sends a warning when an admin computer connects from a new IP. Mobile devices are excluded.
- Wardbell sends a warning when blocked connection attempts between zones pass a placeholder limit, even when the total score is low.
- Wardbell mails name up to three peers behind an identity or data movement alert (`offenders`).
- Wardbell mails and decision logs include identity facts: known network, known port, IPs seen in 7 days and address flaps. The log never holds peer names or IPs.
- Wardbell decision logs include the time, the active families and the active signals.
- Attack lab scripts that record labeled traces from disposable peers: scans, server mirror, idle, roaming, travel and shared key.
- `wardbell-dataset` command that generates labeled synthetic examples.
- Fault-injection traces include timestamped journal entries.

### Changed

- **Breaking API change:** `POST /api/createPeer` now requires `public_key`, the WireGuard public key of the device. An invalid key returns 400 and a key that any device already used, revoked ones included, returns 409. The returned `client_config` holds `PrivateKey = <PRIVATE_KEY>` for the caller to replace.
- Device private keys are created in the browser and never sent to the gateway. The dashboard shows the config once, when the device is created.
- Unknown `/api/` paths return 404 instead of the dashboard page.
- `OpenWardEndpointFlap` alerts on mobile peers only after at least 3 flaps in 15 minutes. Other devices still alert on the first one.
- Fault-injection scripts stop with an error when the Wardbell journal cannot be read.

### Fixed

- Wardbell alerts stay active between two posts instead of being resolved too early by Alertmanager.
- Wardbell resolves the previous alert when the band or family changes.
- The family, duration and sample count in Wardbell alerts match the family that caused the alert.
- Wardbell alerts no longer list families with a zero score or count their peers.
- The Wardbell disk signal starts at 70 % usage instead of comparing with the usual level.
- The deploy form works again after a successful deployment, without reloading the page.

### Removed

- **Breaking API change:** `GET /api/peers/{publicKey}/config` and the config download on the peer page.

### Security

- Device configs are no longer stored. The first start erases the configs and private keys that earlier releases kept in the database. This cannot be undone. Connected devices keep working; see the upgrade notes in `docs/operations.md`.

## 0.8.0 - 2026-12-19

### Added

- Host metrics for memory, load, CPU, disk and inode usage, uptime, conntrack, file descriptors, NIC counters, service state, WireGuard config sync state, peer always-on and peer endpoint info.
- Placeholder alert rules and promtool tests for the host, service, WireGuard state and scrape metrics.
- API denial counters and a failed login counter with a closed reason set and no username or IP labels.
- Wardbell deterministic scoring package with embedded placeholder configuration, bands, floors, harmless-cause filters, confidence, verifier contract and fail-open gate.
- Synthetic trace corpus, deterministic generator, replay command with a golden baseline, and a Wardbell CI workflow.
- The availability floor restricted to `service_down`, `always_on_silent` and `config_sync_failure`; repeated observations of one signal are allowed and saturate below the family weight.
- `openward_peer_age_seconds{peer,zone}` and the `wardbell:always_on_silent` and `wardbell:young_peer` recording rules with promtool tests.
- Wardbell service (`serve`, `once`) with embedded PromQL query config, Alertmanager posting, deduplication, resolve, fail-open self-failure alert and a noop verifier; deployment instructions in `docs/operations.md`.
- Wardbell service computes baseline window counts from `WARDBELL_WINDOW`, rejects `WARDBELL_MODE=active` until a real verifier exists, and rejects duplicate signal IDs in configuration and query JSON; the self-failure alert uses severity `warning`.
- Uncalibrated history fallback: when available baseline windows are 0 or the history query fails or returns no data, floor signals use the placeholder `idf_floor_uncalibrated` (1.0) so isolation breaches and floor signals still send, and the output, alert annotation and summary carry `uncalibrated`; other families stay at 0 and ignore.
- Job-scoped baseline history query with validated placeholder `history_job` (`openward`), rendered with quoting so unrelated scrape targets cannot shrink N and no environment value is injected into PromQL.
- `WARDBELL_MAINTENANCE_UNTIL` (RFC3339, empty means off) replaces the on/off maintenance flag; maintenance applies only while the clock is before the end time, and invalid or past values mean off. The self-failure alert is never suppressed by maintenance.
- Host boot time is read from the integer `btime` line of `/proc/stat` instead of `now - uptime`; a missing or malformed `btime` fails the host scrape and omits the metric. `OpenWardHostRebooted` compares the maximum and minimum boot time over 15 minutes against a placeholder 5 second threshold.
- `openward_peer_always_on` is 1 only for peers in `hidden_server` or `shared_server` zones or with device type `server`; desktop, mobile, laptop, admin workstations and unknown are not always on.
- `wardbell once` dry-run JSON includes contributing families (id, x, score) and signals (id, value, baseline_median, idf, intensity), `floor_family` and `uncalibrated`.
- A baseline history read error posts a deduplicated warning `WardbellSelfFailure` alert (`family=history`, `band=fail_open`) that resolves when the history query succeeds again; zero or empty history (N=0) posts no history alert.

- Wardbell fault-injection scripts for labeled `service_down`, `idle_control`, `manual_traffic` and `manual_endpoint_change` traces, with dry-run defaults, nginx restoration traps and JSON run files under `~/wardbell-runs/`; mirror and lateral drop scenarios are not implemented because there is no server peer.
- Endpoint metrics compare IP addresses only; `openward_peer_endpoint_changes_total` no longer counts port-only rebinds and all endpoint metrics carry the `device_type` label. New counters `openward_peer_endpoint_new_ip_total` (SQLite `peer_endpoint_ips` lookback, placeholder 30 days, pruned) and `openward_peer_endpoint_flaps_total` (A-B-A within a placeholder 10 minutes) were added.
- The previous new-endpoint alert was replaced by `OpenWardEndpointFlap` (warning, every device), `OpenWardServerNewEndpoint` (warning, server), and `OpenWardNewEndpointIP` (info, desktop or unknown). Mobile new IPs are recorded in metrics but do not page on their own; see the trade-off in `docs/observability.md`.
- Alertmanager routes add `email-digest` for info alerts (grouped per alertname, 10 minute wait, 6 hour interval, 24 hour repeat, no resolved mail) and `email-noresolve` for remaining warnings; Wardbell and critical alerts keep immediate email with resolved mail. Wardbell's `new_endpoint` query now uses `openward_peer_endpoint_new_ip_total`.
- `METRICS_ALLOWED_IPS` lets operators allow token-authenticated `/metrics` scrapes from explicit IPv4 hosts in the hidden_server or shared_server range without making them admin; entries are capped at 16 and invalid entries are logged and skipped.
- `OPENWARD_METRICS_TARGET` configures the Prometheus scrape target (default `127.0.0.1:4444`) through a rendered config, and `OBS_VPN_BIND` accepts any local `10.200.200.0/24` tunnel address as well as `10.200.200.1`.
- Upgrade note: `observability/prometheus/prometheus.yml` is no longer tracked; it is generated by `scripts/render-prometheus.sh`. After pulling, run `scripts/render-prometheus.sh` BEFORE restarting Prometheus, otherwise the bind mount points to a missing file.
- `OPENWARD_LISTEN_ADDR` sets the API listen address as `host:port` (default `:4444`, unchanged behaviour); an invalid value stops startup with an error naming the variable.
- `POST /api/logout` revokes every token issued to the caller and returns 204. The dashboard logout button calls it, then clears the local session even when the request fails. The route needs a valid token but is not admin-IP restricted, so holders of a token issued by `/api/auth/claim` can revoke it.
- Login throttling: 5 failed logins in 15 minutes on one client IP, or on one email (case-insensitive), block further attempts on that key with `429`, a `Retry-After` header and a generic JSON error until the window ends. A successful login clears the email key. The limiter is in memory, bounded to 10000 keys and resets on restart. The client IP is `X-Forwarded-For` only when the request comes from `TRUSTED_PROXY`.
- Security headers on every response, API and static dashboard: `X-Content-Type-Options`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, `Permissions-Policy`, `Cross-Origin-Opener-Policy` and a `Content-Security-Policy` limited to same-origin resources. No HSTS, because the dashboard is plain HTTP inside WireGuard.
- New environment variables: `OPENWARD_LISTEN_ADDR` (default `:4444`) and `OPENWARD_JWT_TTL` (default `8h`).

### Changed

- `docs/wardbell.md` sections 3 to 6 and 9 describe the implemented families, formula, bands, restricted floors, filters, verifier contract, service and remaining work. Nothing is measured yet.
- Wardbell `idf` is normalized to `idf_norm = ln(1 + N/(1+n))/ln(1+N)` in `[0,1]` and used for every `x_f` and floor contribution; each distinct signal ID sums its observations (`x_s`), `endpoint_changes` and `new_endpoint` share the placeholder `endpoint_churn` group and the group contributes `max(x_s)` across different signal IDs, and ungrouped signals are their own group. Repeated observations of one signal ID still add before the group maximum. No weights, scales or thresholds were retuned.
- `wardbell once` contributing signal details now include `idf_norm` and `group` alongside the existing fields.
- Synthetic replay bands changed: server ping `send_direct` 29.86 to 19.53, port scan `grey` 15.87 to `ignore` 9.09, stolen key `grey` 17.67 to `ignore` 14.59, tunnel down `send_direct` 8.74 to 6.02, download 8.47 to 5.46, blip 4.42 to 3.12. The two real scenarios that became `ignore` are declared in `known_gaps` with intended band `grey` and a one-line reason; the gate reports them as `KNOWN GAP`, fails if either later meets `grey` (asking for removal), and prints the known-gap list at the end. No weights, scales or thresholds were retuned.
- Replay reports now print the same per-family and per-signal breakdown as `wardbell once` for known-gap scenarios, and the synthetic stolen-key trace was fixed to exercise transfer volume (`rx_spike`, `tx_spike`) alongside the new endpoint; it remains below `grey` at 14.59.
- JWT lifetime is 8 hours instead of 24, configurable with `OPENWARD_JWT_TTL` (a Go duration from `5m` to `24h`; any other value logs a warning and uses `8h`). Tokens carry a `tv` (token version) claim and only `HS256` tokens with an expiry are accepted.
- Every authenticated request loads the user from the database: the username and role used for authorization come from the `users` row, not from the token, so a demoted or deleted user loses access on the next request. A token whose `tv` differs from `users.token_version`, or that has no `tv`, is rejected with 401.
- `users.token_version INTEGER NOT NULL DEFAULT 0` is added at startup to existing databases; the change is idempotent and keeps every row.
- The `Authorization` header scheme is matched case-insensitively (`bearer` is accepted) and extra whitespace between the scheme and the token is tolerated.

### Fixed

- The sleeping-laptop filter now uses per-family counts (`sleeping_laptop_peers_involved`), so sleeping laptops elsewhere cannot excuse a non-laptop peer in identity or availability.
- Repeated observations of one signal ID are each scored with their own value, baseline median, fire count and baseline windows; the output signal order is deterministic.
- Baseline windows are capped by the available Prometheus history so a young baseline does not inflate scores; maintenance suppresses the availability floor with the rest of the non-isolation families, and band boundaries and finite configuration checks are covered by tests.

### Security

- **All existing JWTs are invalidated on upgrade.** Tokens issued before this release have no `tv` claim and are rejected; every user must log in again.
- Every failed login returns the same `401` message, `invalid email or password`, whether the email is unknown, the password is wrong or a field is empty. An unknown email runs a bcrypt comparison against a dummy hash of the same cost, so it costs the same time as a wrong password. Server-side login failures return `500` with a generic message; internal errors are never returned on the login path.
- Logging out, or bumping `users.token_version`, revokes all of a user's sessions at once.

## 0.7.2 - 2026-12-12

### Added

- `OBS_VPN_BIND` opt-in that exposes Grafana (port 3000), Prometheus (port 9090) and Alertmanager (port 9093) on `10.200.200.1` over the VPN; the default stays loopback-only.
- Admin-only Grafana, Prometheus and Alertmanager buttons in the OpenWard dashboard header.
- `scripts/observability.sh`, a Compose wrapper that validates `OBS_VPN_BIND`, adds the VPN override file when it is set, and uses the observability env file.

### Changed

- The pre-start and running-stack checks accept the configured VPN bind and verify the loopback and VPN listeners, including wildcard rejection.
- The OpenWard binary and the embedded dashboard change in this release, so deploying 0.7.2 includes the new binary.

### Docs

- Documented reaching all three dashboards over the VPN, the three ufw rules, boot order, optional mitigations, and troubleshooting.

## 0.7.1 - 2026-12-12

### Fixed

- The observability stack failed to start on hosts where `no-new-privileges` prevents container exec; the Compose stack no longer sets it.
- The rendered Alertmanager configuration was unreadable by the container user; `render-alertmanager.sh` now writes mode 0644.
- `observability-init.sh --check` could print OK with nothing running; it now states that it is a pre-start check, and the new `--check-running` verifies the running stack.

### Added

- A runtime observability smoke test in CI and the `ALERTMANAGER_CONFIG` override for the Alertmanager config bind.

### Changed

- The OpenWard binary is unchanged from 0.7.0.

## 0.7.0 - 2026-12-12

### Added

- Firewall drop counters per zone rule and an endpoint change counter per peer in the Prometheus metrics.
- `METRICS_TOKEN` bearer authentication for `GET /metrics`, with the admin-IP rule unchanged as the fallback.
- Docker Compose observability stack with Prometheus, Alertmanager and Grafana, loopback-only listeners, and file-based secrets.
- Prometheus alert rules for the five Wardbell signals, with promtool unit tests for every alert.
- Wardbell design document.

### Changed

- The MCP `firewall_rules` tool now returns an error when `iptables-save` output exceeds 32 KiB instead of truncating it.

## 0.6.0 - 2026-12-11

### Added

- Read-only MCP server on a separate streamable HTTP listener, with seven no-argument tools for WireGuard status, peers, memory, processes, disk, uptime, and firewall rules.
- MCP access requires an admin-zone source address and a bearer token of at least 32 characters, with constant-time comparison and no dev bypass.
- The MCP listener is disabled by default and a configuration or bind failure never stops the dashboard API on `:4444`.

## 0.5.0 - 2026-12-11

### Added

- Read-only `stats` package that merges the active peers table with live WireGuard counters, without private keys, preshared keys, or client configs.
- Prometheus `GET /metrics` endpoint on a private registry: active peers per zone, per-peer handshake age, receive and transmit counters, WireGuard scrape success, and an `/api` request duration histogram labelled by ServeMux route.
- `/metrics` is restricted to admin-zone source IPs (`10.200.200.2` to `10.200.200.15`).

## 0.4.2 - 2026-12-11

### Added

- `-version` flag, with release builds stamping the tag into the binary via `-ldflags`.
- Prebuilt Linux amd64/arm64 release archives with `SHA256SUMS`, published from a tagged release workflow.

### Changed

- MIT license and restructured documentation (`README.md`, `docs/setup.md`, `docs/operations.md`).

### Fixed

- Show the device type under the zone badge in the dashboard peers table.

## 0.4.1 - 2026-12-11

### Fixed

- Merge live WireGuard handshake and transfer counters into `GET /api/peers` and the per-user peer list without writing to the database; "last seen" now shows a relative time instead of a hardcoded label.
- Refuse to revoke an already revoked peer before touching the database or `wg0.conf`, and hide the internal `-rev-N` IP suffix in the UI.
- Apply the selected peer sort order in the dashboard.
- Remove the dead QR / Force-disconnect controls and the `/dashboard/config` link; the deploy page keeps its working QR display.
- Remove the invented latency, uptime, kernel, version, and server-status values from the dashboard.
- Show real RX/TX byte counters instead of decorative traffic bars.
- Add a logout button and clear the stored token and redirect to the login page on any 401 response.

## 0.4.0 - 2026-12-10

### Added

- GitHub Actions CI: backend `go vet` / `go test` / `go test -race` and a frontend static-export build with a loopback-address gate.

### Fixed

- Sanitize peer names so stored control characters can no longer inject lines into the generated `wg0.conf`; new peers must also match a strict name allowlist.
- Reject unauthenticated request bodies over 1 MiB with `413` and add a 20s `ReadTimeout` to the HTTP server to stop slow-body requests.
- Check `rows.Err()` in the peer listing queries so a mid-iteration error is reported instead of silently truncating `wg0.conf`.
- Make `SyncWgConfig` writes serialized and durable: one package mutex, a unique `0600` temp file in the target directory, `fsync` before rename, and temp cleanup on error.
- Build the frontend with `NEXT_PUBLIC_API_URL=` so a local `.env.local` cannot leak a dev API URL into the static export.

## 0.3.0

- First tagged release.
