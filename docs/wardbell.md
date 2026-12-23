# Wardbell

Wardbell is the last guard before an alert reaches my phone. It watches OpenWard's own data, scores anything unusual with fixed, deterministic rules, and sends an email when something looks wrong.

Status: Wardbell is deterministic and runs in shadow mode: it sends mail and never
blocks anything. It has no AI verifier today. The verifier described in sections
2, 3 and 6 is a design with a tested contract, not a running feature.

Measured so far: the first real traces and one run of each attack lab scenario,
both in section 7. Every weight, threshold and formula constant below is still an
uncalibrated placeholder. Synthetic test traces are labeled synthetic and are not
measurements.

## 1. Why

OpenWard isolates my servers by zone. If one server is compromised, the attacker is stuck inside its zone. That limits the damage but does not tell me it happened.

Attackers now use AI to scan and probe faster. I want a defence that uses the same idea: detect the attempt early, and only wake me up when it is worth it.

A second goal is learning. This project exercises Prometheus, Grafana, Alertmanager, evaluation design, and fine-tuning a small model with a before and after benchmark.

## 2. Goals and non-goals

Goals
- Email me when something in the VPN looks wrong and is probably real.
- Stay silent on known-harmless noise (a scan from the internet, a laptop that went to sleep).
- Measure the AI's contribution against detectors alone.

Non-goals
- No automatic blocking, no writes to WireGuard or the firewall. Wardbell only observes and notifies.
- No raw logs, peer names or IP addresses sent to the model.
- No generic shell access for the model.

## 3. Flow

```mermaid
flowchart LR
  OW[OpenWard /metrics] --> P[Prometheus]
  P --> G[Grafana display only]
  P -->|Prometheus HTTP API| W[Wardbell service]
  W --> D[Detectors and score]
  D -->|below low| I[Ignore]
  D -->|above high| M[Alertmanager]
  D -->|middle band| V[AI verifier]
  V -->|notify or escalate| M
  V -->|suppress| S[Suppress and log]
  V -->|error, timeout or invalid| M
  M --> E[Email]
```

Prometheus pulls `/metrics` from OpenWard every 15 seconds. It never receives
pushed data. Grafana is display only. Wardbell queries the Prometheus HTTP API on
a timer, never Grafana, computes the deterministic score, and only then may hand
a middle-band candidate to the verifier. It never writes to WireGuard, iptables
or the database. Prometheus, Grafana and Alertmanager run in Docker next to
OpenWard on the gateway.

The scoring package, verifier contract, synthetic replay and the runtime
Wardbell service (`backend/cmd/wardbell`, package `backend/src/wardbell/service`)
are implemented in Go. The service queries the Prometheus HTTP API on a timer,
deduplicates alerts, posts to Alertmanager and fails open. The verifier call
itself is still only a noop that errors, so there is no LLM call and no
suppression yet.

## 4. Signals

Families are a closed set. Every signal ID below belongs to exactly one family
and is defined in `backend/src/wardbell/config.json`. Signal values come from the
OpenWard metrics; where no metric exists yet the signal can only be supplied by
future trace input, as noted.

| Family | Signal IDs | Data source | Why it matters |
|---|---|---|---|
| `isolation_breach` | `mirror_drop_server_to_admin`, `mirror_drop_server_to_humans` | `openward_firewall_drops_total{signal="mirror",rule=...}` | A legitimate server never starts a connection toward a user device. |
| `lateral` | `lateral_drop_guest_to_all`, `lateral_drop_gamer_to_internal`, `lateral_drop_gamer_to_guest`, `lateral_drop_employee_to_servers`, `lateral_drop_employee_to_humans` | `openward_firewall_drops_total{signal="lateral",rule=...}` | A scan or probe from a user device. |
| `identity` | `endpoint_changes`, `new_endpoint`, `admin_desktop_new_endpoint`, `young_peer` | `openward_peer_endpoint_changes_total` (IP changes only); `openward_peer_endpoint_new_ip_total` (new IPs for `new_endpoint`; new IPs with `zone="admin"` and `device_type=~"desktop|unknown"` for `admin_desktop_new_endpoint`); `openward_peer_endpoint_info`; `openward_peer_age_seconds` for `young_peer` | Possible stolen key. |
| `data_movement` | `rx_spike`, `tx_spike` | `openward_peer_receive_bytes_total`, `openward_peer_transmit_bytes_total` | Exfiltration or a large legitimate transfer. |
| `availability` | `wireguard_scrape_failure`, `firewall_scrape_failure`, `always_on_silent`, `service_down`, `config_sync_failure`, `peer_db_kernel_mismatch` | `openward_wireguard_scrape_success`, `openward_firewall_scrape_success`, `openward_peer_always_on` with handshake age, `openward_service_up`, `openward_wg_config_sync_success`, `openward_wg_peers_db_active` and `openward_wg_peers_kernel` | Tunnel, service or configuration failure. |
| `host_stress` | `memory_available_low`, `load_high`, `disk_used_high`, `conntrack_high`, `fds_high` | the `openward_host_*` metrics | Host resource pressure as context. |

Endpoint metrics compare IPs only, so a port rebind is not a change. New IPs are
counted against a placeholder 30 day seen-IP lookback in SQLite, and A-B-A
flaps within a placeholder 10 minute window; the alert rules for those counters
are in `docs/observability.md`.

`admin_desktop_new_endpoint` adds `device_type=~"desktop|unknown"` to the admin
zone filter because a mobile admin peer normally gets new IPs while roaming
between Wi-Fi and 4G; mobile new IPs remain counted in the aggregate
`new_endpoint` signal without a floor.

Always-on mapping: a peer is always on only when its zone is `hidden_server` or
`shared_server`, or its device type is `server`. Desktop, mobile, laptop, admin
workstations and unknown device types are not always on. The mapping lives in
one function in `backend/src/metrics` and is exposed as
`openward_peer_always_on{peer,zone}`.

Supporting counters, not yet mapped to a family: `openward_api_requests_denied_total{reason}`
with the closed reasons `admin_ip`, `unauthorized`, `forbidden`, `metrics_token`,
and `openward_login_failures_total` with no labels. They carry no username or IP.

Known harmless filters are applied before scoring and reported in the output:
- `maintenance_window`: suppresses every family except `isolation_breach`, which
  is never filtered. This includes `availability` and its floor signals
  `service_down`, `always_on_silent` and `config_sync_failure`, so during
  maintenance the availability floor does not apply and only `isolation_breach`
  can alert. Maintenance is planned work, so this suppression is deliberate and
  the filter is always reported in the output. In the service it is set from
  `WARDBELL_MAINTENANCE_UNTIL` (RFC3339) and applies only while now is before
  that time; empty, invalid or past values mean off. The Wardbell self-failure
  alert is never suppressed by maintenance.
- `sleeping_laptops`: excuses `identity` and `availability` signals only when
  every peer involved in that family is a sleeping laptop. The input carries a
  per-family map, `sleeping_laptop_peers_involved[family]`; a family is excused
  only when `peers_involved[family] > 0` and the map value is at least
  `peers_involved[family]`. Sleeping laptops in another family or elsewhere do
  not excuse this family, and a mixed family is not excused. Map keys outside
  `identity` and `availability` are rejected, as are negative values and values
  above `peers_involved[family]`. The service sends an empty map because no
  per-family sleeping-laptop data source exists yet.

## 5. Scoring

The deterministic scorer lives in `backend/src/wardbell`. It is pure Go with no
I/O, no clock and no randomness. The embedded config is decoded with
`DisallowUnknownFields` and validated at load (positive weights summing to 100,
every signal mapped to exactly one family, no duplicate IDs, known scales).

Placeholder family weights `W_f` (sum 100):

| Family | `W_f` |
|---|---|
| `isolation_breach` | 35 |
| `lateral` | 20 |
| `identity` | 20 |
| `availability` | 10 |
| `data_movement` | 10 |
| `host_stress` | 5 |

For each signal `s` in family `f`:

- `idf_s = ln(1 + N / (1 + n_s))`, where `N = baseline_windows` and
  `n_s = fires_in_baseline`.
- `idf_norm_s = idf_s / ln(1 + N)`, in `[0, 1]`. Every `x_f` contribution uses
  `idf_norm_s`; the raw `idf_s` is kept in the output for reference. When `N` is
  0 (no usable history), signals that belong to a floor use the placeholder
  `idf_floor_uncalibrated` (1.0) as their `idf_norm`, so their `x` stays above 0
  and the floor still sends; other signals keep `idf_norm_s = 0` and raw
  `idf_s = 0`. The output is then marked `uncalibrated`.
- `intensity_s = clamp((value - baseline_median) / scale_s, 0, 1)`, where
  `scale_s` is the per-signal placeholder scale from the config.
- For each distinct signal ID `s`, `x_s = sum over its observations of
  idf_norm * intensity`, where every observation uses its own `Value`,
  `BaselineMedian`, `FiresInBaseline` and `BaselineWindows`. Repeated
  observations of one signal ID add; input order does not matter.
- Correlation groups: a signal may have an optional placeholder `group` in the
  config. Inside a family, signals with the same group contribute
  `max(x_s)` once across the different signal IDs in that group; signals
  without a group are their own group. The group maximum applies only across
  different signal IDs, never across observations of the same ID. The default
  config sets `endpoint_churn` on `endpoint_changes`, `new_endpoint` and
  `admin_desktop_new_endpoint`, because they come from the same counter. No other
  signal has a group.
- `x_f = sum over effective groups in f of max(x_s)`, so `x_f` is the sum of one
  maximum per group. A single observation of an ungrouped signal contributes at
  most 1 before saturation, while repeated observations of that signal add.
- `sat_f = x_f / (x_f + k)` with placeholder `k = 1.2`.
- `score = sum(W_f * sat_f)` over the families.

Bands (placeholders): `score < 15` is `ignore`; `15 <= score < 40` is `grey`
(goes to the verifier); `score >= 40` is `send_direct`. Floors live in the config
and force a band when a family's `x_f` is above the floor threshold. The default
config has four floors, evaluated in order: `isolation_breach` above 0 forces
`send_direct` for any signal (the required signal-1 floor); `availability` above
0 forces `send_direct` only for the signal IDs `service_down`,
`always_on_silent` and `config_sync_failure`; `identity` above 0 forces `grey`
only for `admin_desktop_new_endpoint` (the query excludes mobile peers with
`device_type=~"desktop|unknown"`); and `lateral` above 0.5 forces `grey` over
the whole lateral family `x_f`. An empty `floor_signals` means the floor uses
the family `x_f`, not a per-signal sum, and `x_above` is a strict comparison.
The first matching floor wins, so the isolation and availability floors stay
prioritary over the grey floors; identity is evaluated before lateral. A lone
`wireguard_scrape_failure` or `firewall_scrape_failure` does not force
`send_direct` and is scored normally. The restricted availability floor is a
design decision, not a gate workaround: the availability weight is 10, so
availability signals that represent a real outage use the floor, while scrape
blips stay in the normal bands. The lateral threshold 0.5 is a placeholder.
With this floor the synthetic port-scan band changes to `grey`; the golden has
been refreshed deliberately (see the lab results and known gaps below).

**Expected behavior:** in shadow mode, every new IP for an admin desktop peer
(`device_type` desktop or unknown) produces a `grey` band and a warning email,
because the verifier is a noop. Mobile admin peers are excluded from this floor
and remain only in the aggregate `new_endpoint` signal. This is deliberate, to
collect real cases that the future verifier must decide. Weights, thresholds and
scales remain placeholders; no accuracy, precision or AI contribution is
claimed.

Confidence is separate from severity and lives in `[0, 1]`. It is computed per
contributing family from four placeholder terms: the current nonzero run /
300 seconds (weight 0.3), peers involved / 4 (weight 0.2), evaluation points
with data / 12 (weight 0.2), and families that fired / 3 (weight 0.3). For
`identity` and `data_movement`, peers involved is the count for that family. For
`availability`, `host_stress`, `lateral` and `isolation_breach`, peer count is
not meaningful: that term is not applicable, so it is dropped and the remaining
weights are renormalized. Overall confidence is the score-weighted mean of the
contributing families' confidences; a family with `x = 0` contributes nothing.
A single short blip with one peer, one sample and one family stays low.

The duration is the length of the current run of consecutive evaluation ticks
where the family was nonzero. The `serve` loop keeps per-family runs and the
evaluation ticks with data in memory, so duration starts at one interval and
resets after a zero tick. The stateless `once` command reconstructs the run and
the number of data points from Prometheus range history; when that history is
unavailable it uses the window fallback values, computes what it can and sets
`confidence_partial` in the output and decision. Alert annotations carry the
real `duration_seconds` and `samples` from the decisive family (the applied
floor family, otherwise the top-score family), list only peer refs from
contributing families, and add `confidence_partial=true` when the history was
partial. The
confidence constants (300 s, 4, 12, 3 and weights 0.3/0.2/0.2/0.3) are
placeholders; calibrate them from recorded traces in v0.9.0.

Repeated observations of the same signal ID are allowed and are summed for that
signal ID. Each observation is scored with its own `Value`, `BaselineMedian`,
`FiresInBaseline` and `BaselineWindows`; the resulting `idf_norm * intensity`
products add to `x_s`. Signals without a group are own groups, so repeated
observations of one ungrouped signal add and approach, but never reach, the
family weight through saturation; different signals in the same group compete by
`max(x_s)`, and different groups add. Input order does not matter: within a
signal ID observations are ordered by `Value`, then `BaselineMedian`, then
`FiresInBaseline`, then `BaselineWindows`, all ascending, which is the tie-break
for the output signal list. Output is deterministic JSON:
score, confidence, confidence_partial when true, uncalibrated, band,
floor_applied, floor_family when a floor fired, families (each with id, x, score
and per-signal id, idf, idf_norm, intensity, group in signal-ID order then the
observation order above) and the applied filters. There are no maps in the
output, so the same input gives byte-identical JSON. The `wardbell once` dry-run
JSON additionally lists the contributing families (id, x, score) and their
contributing signals (id, value, baseline_median, idf, idf_norm, intensity,
group), plus duration_seconds, samples, confidence_partial, `floor_family` and
`uncalibrated`; it contains IDs and numbers only, never peer names or IPs.

### Alert annotations

Normal alert annotations carry the existing numbers and peer refs `p1..pN`; an
optional one-line `offenders` annotation names at most three peers per family
for `identity` and `data_movement`. It is generated only when posting a normal
`grey` or `send_direct` alert to Alertmanager. The queries live under the
`offenders` key in `queries.json` and use the same strict placeholder validation
as the signal queries.

The `family` label and the dedup key use the decisive family: the family that
owns the applied floor when a floor applies, otherwise the top-score family.
`duration_seconds` and `samples` come from that same family's current run and
data-point count; a decisive family with no contribution gives zero. The
`families` annotation lists only families with a positive score, up to the
placeholder top-three cap, and is `none` when every family scores zero.

| Family | Offender source | Fields shown |
| :--- | :--- | :--- |
| `identity` | Peers with `increase(openward_peer_endpoint_changes_total[window]) > 0`, `increase(openward_peer_endpoint_new_ip_total[window]) > 0`, or age below 1 hour, sorted by descending value; the current endpoint comes from `openward_peer_endpoint_info`. | peer, zone, device type, current endpoint |
| `data_movement` | Top peers by receive plus transmit rate, sorted by descending value. | peer, zone, device type |

`isolation_breach`, `lateral`, `availability` and `host_stress` have no per-peer
attribution and emit no offenders. When a floor applies, only the family that
owns the floor is eligible for the offender lookup. Without a floor, only
families whose score is at least the placeholder
`PlaceholderOffenderMinFamilyScore` (1.0) are eligible. A family that is not
eligible adds no peers to the mail. Only peers with a value above 0 are
eligible; a zero-value peer never fills a top-three slot, and a family with no
positive peer is omitted from the annotation. The
annotation is capped at three peers per family and 300 characters total; line
breaks and control characters are removed. A query error or timeout is ignored:
the alert is still posted without `offenders`. Self-failure and history-failure
alerts never carry it. This is a fictitious format example:

```text
identity: My_phone (admin, mobile, 198.51.100.10:51820); data_movement: laptop (admin, desktop)
```

Normal alerts can also carry a one-line `facts` annotation for the identity
offenders, described in "Identity facts" below.

Privacy rule: peer names and endpoint IPs may appear only in the Alertmanager
mail annotations (`offenders`; `facts` has peer names but no IP or port). They are never written to the decision log or journal, traces,
`journal.entries`, the synthetic dataset, the verifier input, the `peers`
annotation (which stays `p1..pN`), or the self-failure and history-failure
alerts.

Every firing alert, including self-failure and history-failure, is posted with
`endsAt = now + PlaceholderFiringTTL` (placeholder: the 10 minute dedup window
plus the 5 minute Alertmanager `resolve_timeout`), while explicit resolves still
use `endsAt = now`.

The dedup key is `band|family`, with `family` being the decisive family. When a
normal alert key differs from the active normal alert key, Wardbell first posts
a resolve for the previous alert using its stored labels and annotations with
`endsAt = now`, then posts the new firing alert. A failed resolve sets
`post_failure` but does not block the new alert. A same-key tick keeps the
existing dedup and 10 minute refresh behavior; mode off posts nothing.

### Decision log fields

Each `wardbell once` or `wardbell serve` line remains one JSON object with the
existing fields unchanged. The enriched fields are:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `time` | string | RFC3339 UTC time of the tick, for example `2026-12-17T11:57:00Z`. |
| `families` | array | Active families only. A serve line has `{name, x, score}`; the `once` dry-run keeps its existing `{id, x, score, signals}` family object and adds `name`. |
| `signals` | array | Active signals only (`x > 0`), each `{name, family, value, baseline_median, intensity, idf_norm, x}`. `x` is the summed `x_s` contribution for that signal ID; repeated observations use the first observation's value fields. |

The new fields contain only closed signal and family names plus numbers; they
never contain peer names, IPs or free text. The list is bounded to active
signals, not all configured signals. A serve line omits `families` and `signals`
when nothing contributed.

### Identity facts

An identity alert says that a peer has a new endpoint. The facts add how that
endpoint compares with the peer's earlier ones. They are read from Prometheus
after scoring and are informative only: they never change a score, band, floor,
confidence, label or dedup key.

They are computed on every `serve` tick whose band is `grey` or `send_direct`
and whose identity family is eligible under the offender rule above, including
deduplicated ticks, for the same peers, order and cap of three. `wardbell once`
does not compute them.

| Fact | Type | Meaning |
| :--- | :--- | :--- |
| `history_available` | bool | At least one parsable endpoint exists in the prior history. |
| `known_ip` | bool | The current IP is in the prior history. |
| `known_network` | bool | The current IP shares a prefix with a prior IP: IPv4 `/16`, IPv6 `/32` (placeholders). |
| `known_port` | bool | The current source port is in the prior history, on any IP. |
| `ips_7d` | int | Distinct IPs in the prior history plus the current one. |
| `flaps` | int | Endpoint flaps in the window, rounded; 0 when there is no series. |

The prior history is the 7 days before the current window
(`openward_peer_endpoint_info[7d] offset <window>`), so the current episode does
not count as its own history. The three `known_*` facts are false when
`history_available` is false. A peer whose current endpoint does not parse has
no facts.

The decision log gets two fields, both omitted when empty or false:

| Field | Type | Meaning |
| :--- | :--- | :--- |
| `identity_facts` | array | One `{zone, device_type, history_available, known_ip, known_network, known_port, ips_7d, flaps}` object per peer. `zone` and `device_type` come from a closed set, otherwise `unknown`. |
| `identity_facts_failure` | bool | The lookup ran and failed or exceeded its 2 second budget. The alert is still posted, without facts. |

The log fields never contain a peer name, IP, port, prefix or query error. The
`facts` mail annotation names the peer, uses the same cleaning and 300 character
cap as `offenders`, and is omitted when there are no facts. Fictitious example:

```text
desk-one: known network, known port, 9 IPs in 7 days, 0 flaps; desk-two: no history, 1 IPs in 7 days, 0 flaps
```

Limits:

- A shared `/16` is a rough proxy for "same network", not an operator lookup.
  Unrelated networks can share one, and one operator can use several.
- WireGuard keeps one endpoint per peer, so two devices sharing a key show up
  only as flaps.
- An episode that lasts longer than the window enters its own history, so its
  endpoint becomes known on later ticks.
- The history query returns one row per endpoint for all peers. A response over
  the 1 MiB cap counts as a failure.
- The facts are not a verdict. A known network does not prove that a change is
  legitimate, and a new one does not prove that a key was stolen.

The baseline window count `N` is computed from the service window as
`7d / WARDBELL_WINDOW` (2016 at 5m, 672 at 15m, 336 at 30m) and the baseline
subquery step equals the window, so `count_over_time` cannot exceed `N`.
`N` is no longer stored in `queries.json`; the service rejects a window that
does not divide 7d.

The service also caps `N` at the available Prometheus history. The embedded
`history` query is `min(count_over_time(up{job="openward"}[7d]) /
count_over_time(up{job="openward"}[window]))`, where `openward` is the
placeholder `history_job` from `queries.json`; the job is validated and rendered
with quoting, never read from the environment, so a newer unrelated scrape
target cannot shrink `N`. The result is floored to whole windows and
`N = min(7d / window, available)`. This is a calibration guard for a young
Prometheus: without it every signal would look rare during the first days and
scores would be inflated. With it, `N` is lower until 7 days of history exist,
so scores are lower and thresholds should not be trusted until then.

If the history query fails, returns no data, or yields no usable windows, `N` is
0 and the output is marked `uncalibrated`. Floor signals (all `isolation_breach`
and `lateral` signals, the availability floor signals and
`admin_desktop_new_endpoint`) use the placeholder `idf_floor_uncalibrated` (1.0)
so they still alert through their floor; other signals score 0. The `uncalibrated` flag is
in the output, the alert annotation and the deterministic summary. This keeps
zero or unavailable history from silencing the floor signals while keeping other
families quiet.

A history query error (as opposed to a zero or empty result, `N = 0`) also posts
a placeholder warning self-failure alert: labels `alertname=WardbellSelfFailure`,
`severity=warning`, `family=history`, `band=fail_open`; annotations
`fail_open=1`, `history_failure=1` and a fixed summary. It uses the same 10
minute placeholder dedup as the other self-failure alert and is resolved when
the history query succeeds again. A successful history query with `N = 0` posts
no alert. History read errors still leave the scoring path in the uncalibrated
state above so floor signals are not silenced.

Placeholder constants, all in `backend/src/wardbell/config.json` unless noted:
family weights (35/20/20/10/10/5), per-signal scales, optional correlation
`groups` (`endpoint_churn` on `endpoint_changes`, `new_endpoint` and
`admin_desktop_new_endpoint`), `saturation_k` 1.2, bands 15 and 40, all four
floors (including the lateral grey floor at `x_above` 0.5),
`idf_floor_uncalibrated` 1.0
(an `idf_norm` value), and confidence constants (300 s, 4, 12, 3 and weights
0.3/0.2/0.2/0.3; these confidence constants are placeholders). `queries.json` holds placeholder
PromQL, firing thresholds, the 7d baseline span, the `history_job` placeholder
(`openward`), the history query and the `offenders` instant queries. Alert thresholds in
`observability/prometheus/rules/openward.rules.yml` are placeholders too. The
always-on mapping (only `hidden_server`/`shared_server` zones or `server`
devices are on; desktop, mobile, laptop, admin workstations and unknown are not)
is a placeholder assumption. Synthetic trace labels are constructed, not measured.

## 6. AI verifier

Not running today and not planned for now (see section 9). This section describes
the contract and gate that exist in the code.

Only middle-band candidates reach the verifier, and only after the deterministic
score. The verifier cannot raise or lower severity.

Input is built by `BuildVerifierInput` from a scored window: numbers only, peer
names replaced by per-window refs `p1..pn`, zones limited to the closed set
`admin`, `hidden_server`, `shared_server`, `employee`, `gamer`, `guest`. It
contains signal and family IDs, `idf` and intensity numbers, counts and the
band/floor/filter state. It carries no IP addresses, no peer names, no endpoint
strings and no free text. The caller supplies the zone for each peer ref, and
the zones are validated against the closed set. `JSON()` renders it and
`Summary()` renders a deterministic template string generated by code from the
numbers, not by a model.

Output is strict JSON:

| Field | Values |
|---|---|
| `decision` | `notify`, `suppress`, `escalate` |
| `reason_code` | `scan_pattern`, `key_compromise_suspected`, `known_backup_window`, `laptop_sleep`, `benign_transfer`, `transient_blip`, `service_failure`, `unknown` |
| `confidence` | number in `[0, 1]` |

Parsing uses `DisallowUnknownFields`, rejects trailing data, missing fields,
unknown decisions or reason codes, and out-of-range confidence.

The gate (`Decider.Decide`) is fail-open:
- Any provider error, timeout, empty response, invalid JSON or invalid output
  returns `notify` and records the failure reason (`error`, `timeout`, `empty`,
  `invalid_output`).
- A valid `notify` or `escalate` decision returns `notify`.
- `suppress` is returned only when the output is fully valid, the band is `grey`,
  no floor applied, and shadow mode is off.
- Shadow mode returns the verdict for logging but always acts as `notify`.
- A suppress verdict on a direct-send band, or with a floor applied, still
  returns `notify` and records `band_not_grey` or `floor_applied`.

No model call is made by this package. The verifier provider, timeout budget and
logging of shadow verdicts are still missing. Until a real verifier exists the
service rejects `WARDBELL_MODE=active` at startup; `off` and `shadow` are the
only accepted modes, and suppression is reachable only by calling the Decider
directly. The synthetic replay in Phase 5
uses the deterministic scorer and bands only, not the verifier.

## 7. Evaluation

Labels come from fault injection on my own server, so no label is generated by a model.

| Scenario family | Expected |
|---|---|
| A server pings a user device | real |
| Port scan from a guest or employee peer | real |
| Stolen-key simulation: handshake from a new address | real |
| Tunnel or service down | real |
| Large legitimate download | benign |
| Laptop goes to sleep | benign |
| Brief blip that heals itself | benign |
| Planned maintenance window | benign |

Synthetic replay bands before and after the `idf_norm` and correlation-group
change (weights, scales and thresholds were not retuned):

| Scenario | Old band (score) | New band (score) |
|---|---|---|
| A server pings a user device | `send_direct` (29.86) | `send_direct` (19.53) |
| Port scan from a guest or employee peer | `grey` (15.87) | `ignore` (9.09) |
| Stolen-key simulation | `grey` (17.67) | `ignore` (14.59) |
| Tunnel or service down | `send_direct` (8.74) | `send_direct` (6.02) |
| Large legitimate download | `ignore` (8.47) | `ignore` (5.46) |
| Laptop goes to sleep | `ignore` (0.00) | `ignore` (0.00) |
| Brief blip that heals itself | `ignore` (4.42) | `ignore` (3.12) |
| Planned maintenance window | `ignore` (0.00) | `ignore` (0.00) |

The floor scenarios still send. Before the lateral grey floor, the port-scan
and stolen-key scenarios scored 9.09 and 14.59 and landed in `ignore`. The
lateral floor now places a lone lateral drop in `grey` because its family `x_f`
is above 0.5 even though the score remains 9.09. The synthetic replay golden has
been refreshed: the synthetic port-scan gap is closed by the lateral floor
(synthetic only), and the synthetic stolen-key scenario remains a known gap.
No weight, scale or threshold was retuned.

### First real traces

The first real trace set covers nine idle, upload and download runs (three
each), one mobile endpoint change and one `service_down` run. It contains 170
benign ticks: every tick scored `ignore`, no alert mail was sent, and the
maximum score was 10.98.

`disk_used_high` was a level signal treated as a deviation, so its rolling
median did not make sense and it stayed at about x=0.67 with disk at 49 %
against a 39 % median. It now uses the absolute 70 % floor (`vector(0.7)`) with
the unchanged 0.15 scale: it contributes zero below 70 % and reaches intensity
1 at 85 %.

Known limit: with one peer, the identity family cannot reach the grey band on
score alone (its maximum is about 12.5), so a stolen key alone does not alert;
the `admin_desktop_new_endpoint` floor is the deliberate exception for a new IP on an
admin desktop peer. This needs a follow-up version.

A follow-up measurement showed the first admin floor sent 4 mails in 80 minutes,
all caused by an admin mobile peer with 2 new IPs in 3 hours while roaming
between Wi-Fi and 4G. The Prometheus alert rule already excluded mobile peers;
the Wardbell signal now does too with `device_type=~"desktop|unknown"`, and
mobile new IPs stay in the aggregate `new_endpoint` without a floor.

Weights, thresholds and scales remain placeholders; no accuracy, precision or
AI contribution is claimed.

### Attack lab results

All runs are scripted on our own disposable lab peers, one run per scenario:

| Scenario | Label | Result | Max score | Firewall drops |
|---|---|---|---|---|
| Guest scan | real | grey 19 of 19 | 10.17 | 9613 |
| Gamer lateral | real | grey 18 of 18 | 19.55 | 6487 + 2331 |
| Employee lateral | real | grey 19 of 19 | 13.36 | 2068 + 6820 |
| Server mirror | real | send_direct 18 of 18 | 22.67 | 747 + 8265 |
| Idle, lot B peers | benign | ignore 18 of 18, no mail | 6.64 | none |
| Admin roaming | benign | grey 15 of 19 | 7.62 | none |
| Admin travel | benign | grey 14 of 19 | 7.65 | none |
| Shared admin key | real | grey 15 of 19 | 7.44 | none |

How to read them:

- The bands come from the floors. No score reached `send_direct` (40), and only
  the gamer and server mirror runs passed the `grey` threshold (15).
- The gamer score includes an unrelated mobile peer that was roaming.
- The gamer and employee runs were too close together, so their alerts merged
  into one episode.
- The server mirror mail left about 1 minute after the scenario started.
- Simple Prometheus threshold rules alerted as fast on the lateral and mirror
  scenarios. No better detection is claimed.
- Roaming and travel alert by design: a new IP on an admin computer always
  warns.
- Shared key: up to 5 flaps in the window. 13 of the 15 `grey` evaluations showed
  a known network and port, so `flaps` must be read before the `known_*` facts.
  The first one showed a new network and 0 flaps, exactly like travel.
- A stolen key used while its owner is offline cannot be told apart from travel.
- After lot B, the service ran about 48 hours with real devices connected: about
  2800 evaluations, no alert. That traffic was not independently verified as
  benign.

First results, recorded before the lateral floor existed:

- Idle control with the lab peers: 19 `ignore` ticks, maximum score 1.72, no
  mail.
- Guest scan: 9571 real `guest_to_all` drops in 240 seconds. The lateral signal
  saturated at `x = 1`, but the maximum score was 10.92, so the scan was
  `ignore`. The lateral family alone is capped at `20 * 1 / 2.2 = 9.09` for one
  rule, below `ignore_below` (15), which is why the family now has a `grey` floor
  at `x_f > 0.5`.
- Admin roaming, `benign`: `grey` for 15 ticks through the identity floor,
  maximum score 8.78. This run was first published as "Stolen key" with the label
  `real`. That was wrong: it was the same device getting a new IP on the same
  network.

Limits: these are scripted attacks on our own disposable lab peers, not real
attackers. `host_stress` during the first guest scan is an artifact because the
attacking tool runs on the host. Drop counters are not attributed per peer, so
`offenders` cannot name the source of a lateral drop. No benign lateral drop has
been observed yet and the false-positive rate is unknown, which is why this is a
`grey` floor and not `send_direct`. The first IP of a new peer is never counted
as a new endpoint IP by the endpoint tracker; this is intentional.

Weights, thresholds and scales remain placeholders; no accuracy or AI
contribution is claimed.

### Known gaps

A lone endpoint change does not reach `grey` on score with normalized `idf`: a
lone observation of one ungrouped signal (or one observation of each endpoint
signal in the `endpoint_churn` group, whose signal totals are both 1) at
`idf_norm` 1 and intensity 1 gives `x_s = 1`, group maximum `x = 1`, saturation
`1/(1+1.2)`, and `20 * 0.4545 = 9.09`. A lone lateral rule drop has the same
9.09 score, but the lateral grey floor (`x_f > 0.5`) now moves it to `grey`; the
real lab scan is recorded above. Calibration still needs real labeled traces,
not retuned placeholders. The remaining synthetic scenario known gap is:

- `stolen_key_new_endpoint` exercises the endpoint group plus transfer volume;
  the generator originally omitted the volume signals, so that trace was fixed
  to include `rx_spike` and `tx_spike`. It now scores 14.59 (identity 9.09 plus
  data_movement 5.50), still below `grey` and therefore still a known gap.

The synthetic replay golden has been refreshed: `port_scan_guest_or_employee`
is recorded in `grey` with the lateral floor and is no longer a known gap
(synthetic only); `stolen_key_new_endpoint` remains the only synthetic known
gap.

Lateral and mirror drops are recorded by the attack lab, which has its own server
peer; the results are above. Each scenario has one run with the current rules, so
the variation between runs is unknown.
The known-gap list is printed at the end of every replay report.

The synthetic trace format is JSON Lines, one record per scenario with
`synthetic`, `scenario`, `label` and `window`. Each window carries
`peers_involved` and the context map `sleeping_laptop_peers_involved`; in the
`laptop_sleep` trace every identity and availability peer involved is a sleeping
laptop. Synthetic records stay labeled synthetic; they are not measurements.

The data is split by scenario family: whole families are held out, never random rows.

Metrics, each from a command:
- Missed real incidents. Target: 0.
- False emails per week.
- Model calls and time per decision.

Three systems compared:
1. Detectors alone.
2. A prompted model.
3. A fine-tuned small model with LoRA on a rented GPU, only if the prompted one is not good enough. Training lives in a separate lab repo, runs are logged to an MLflow experiment named `wardbell`, and the training data comes only from the injected scenarios.

The CI gate is deterministic: recorded scenario traces are replayed through detectors and scoring without any model. Model evaluation runs locally and is logged to MLflow.

### Synthetic dataset generation

`go run ./cmd/wardbell-dataset --out wardbell-datasets/run1` (from `backend/`)
writes labeled synthetic verifier examples with the deterministic scorer. It
takes `--seed` (default 1), `--per-family` (default 200) and optional
`--train`, `--val` and `--test` family lists. It refuses to write into a
directory that already holds a dataset, and the `wardbell-datasets/` directory
is ignored by git; generated data is never committed.

It writes `train.jsonl`, `val.jsonl`, `test.jsonl` and `manifest.json`. Each
line has `id`, `synthetic` (always true), `family`, `variant`, `label`
(`real` or `benign`), `split`, `band`, `reaches_verifier` (true only for the
`grey` band), `input` (the numbers-only `VerifierInput` from section 6) and
`target` (`decision` and `reason_code` from the closed sets; there is no
confidence). The manifest records the seed, the split table, counts per family,
variant and band, the number of examples reaching the verifier per split and the
number of windows the scorer rejected. The command also prints a family by band
table. The same seed and options give byte-identical files.

Each example is a window built from its family's base signals, peers and
context (the same families as the replay traces), then scored and converted
with `BuildVerifierInput`. A seeded `math/rand` varies the signal value factor
(log-uniform in 0.3 to 3.0), duration (120 to 400 s), samples (4 to 20), hour,
weekday and the number of peers (1 to 3). Zones come from a fixed list per
family. The targets are constructed from the family:

| Family | decision | reason_code |
|---|---|---|
| `server_pings_user` | `notify` | `unknown` |
| `port_scan_guest_or_employee` | `notify` | `scan_pattern` |
| `stolen_key_new_endpoint` | `escalate` | `key_compromise_suspected` |
| `tunnel_or_service_down` | `notify` | `service_failure` |
| `large_legitimate_download` | `suppress` | `benign_transfer` |
| `laptop_sleep` | `suppress` | `laptop_sleep` |
| `self_healing_blip` | `suppress` | `transient_blip` |
| `planned_maintenance` | `suppress` | `known_backup_window` |

Variants stay inside their family so the split holds. `base` is the plain
window. `real_during_maintenance` puts every real family inside a maintenance
window while the label stays `real`; it is the case where suppression would
silence an attack. `benign_high_intensity` draws the value factor from 2.0 to
3.0 for the benign families.

The split is by whole family, never by row. By default the test set is
`stolen_key_new_endpoint` and `self_healing_blip`, the validation set is
`port_scan_guest_or_employee` and `planned_maintenance`, and the training set is
the other four. The command rejects a split in which a family appears twice,
a family is unassigned or unknown, or a set has no real or no benign family.

Limitations:

- The distribution is constructed by this generator. Labels and targets come
  from the scenario name, and signal values are scaled copies of the replay
  traces, so the data says nothing about real traffic.
- It cannot support a claim of 0 missed real incidents or any other accuracy
  figure. The test set for such a claim is real injected traces (section 11).
- The thresholds and weights are placeholders. With them, several real families
  land in `ignore` (the known gaps above) and the benign families do not reach
  `grey`, so the set that actually reaches the verifier is small and may hold
  one label. After calibration the `grey` set will change, and the dataset must
  be regenerated.
- Intensity saturates at 1, so the `benign_high_intensity` variant changes few
  scores. Zones are constant per family, so a model can learn the family from
  the zones. Duration and samples use one range for every family, including the
  blip, which is short in the replay traces.
- Records are written in family order, not shuffled.

## 8. Threat model

- Attacker text in peer names or logs: the model never sees it.
- A silenced real attack is the worst failure. Mitigations: fail open, shadow mode first, suppression only for classes proven safe, and the high band never goes through the AI.
- A stolen Wardbell credential: Wardbell has read-only access and cannot change the network.
- The SMTP password lives in an environment variable on the server, never in the repository.

## 9. Release plan

| Release | Content |
|---|---|
| v0.7.0 | Firewall drop counters and an endpoint change counter; `METRICS_TOKEN` bearer auth for `/metrics` in addition to the admin-zone source check; Docker Compose stack with Prometheus, Alertmanager and Grafana on host networking with loopback-only listeners; alert rules for all five signals with thresholds still placeholders. Rules are matched by source and destination range, so `wg0.conf` generation is unchanged. No AI. |
| v0.7.1 | Observability fixes: removed `no-new-privileges` after container exec failures, made the rendered Alertmanager config readable by the container user, added `--check-running`, a runtime smoke test and a secrets bootstrap script. |
| v0.7.2 | VPN opt-in for the three dashboards, admin-only dashboard links, `scripts/observability.sh`, and the corresponding docs and checks. |
| v0.8.0 | API hardening (configurable listen address, token version and DB-backed role check, login throttling, Bearer parsing, security headers), host metrics and alert rules, the deterministic scorer and Wardbell service in shadow mode with a noop verifier, and fault-injection scripts. No AI verifier. |
| v0.9.0 | Attack lab with recorded real traces, floors for lateral drops and new admin computer IPs, alert fixes (firing lifetime, resolve on key change, decisive family, offenders), identity facts, browser-created device keys. No AI verifier. |
| Now | Implemented: the deterministic scorer with four floors, the service (`serve`, `once`) in shadow mode with a noop verifier, Alertmanager posting with dedup, resolve and fail-open self-failure alerts, `offenders` and `facts` in the mail, families, signals and identity facts in the decision log, the attack lab scenarios of lots A, B and C, and the synthetic replay and dataset generator. |
| Still missing | Calibrated weights and thresholds; repeated lab runs (each scenario has one run with the current rules); an independently verified benign baseline; per-peer firewall drops; SSH auth log metrics; a per-family sleeping-laptop data source for the service; a verifier, and with it suppression and `active` mode. |
| Later | Calibration of weights and thresholds from recorded traces, and any model evaluation against the deterministic scorer. |

No LLM verifier is planned for now, because the identity facts and simple rules
cover the recorded cases. This was not tested against a model.

## 10. Open questions

- Which firewall rules to count exactly, and whether per-rule counters are enough to tell a scan from noise.
- Which model to use for the prompted baseline.
- Normal rates per rule: to be measured on the live server before choosing thresholds.
- Whether the availability floor should stay in the default config, given that the availability weight of 10 cannot reach the grey band.
- Whether the sleeping-laptop filter may use per-family counts only, or needs per-peer laptop flags in the window input.
- Which metric should feed `young_peer`, and whether always-on-silent should become one combined metric.
- Which verifier model and timeout budget to use, and how shadow verdicts are logged.
- Where the service should get per-family sleeping-laptop counts; today it sends an empty map.
- Whether maintenance should suppress the availability floor signals; the current rule suppresses them along with the rest of availability.

## 11. Fault injection

Real labels come from fault injection on the gateway. The scripts in
`scripts/fault-injection/` are run by the operator on the gateway and never in
CI. Their traces are labeled `real` or `benign` by the scenario and are inputs
for calibration, not measurements.

| Script | Default label | Default `--settle` | Action |
|---|---|---|---|
| `service_down.sh` | `real` | 600 s | Stop nginx for `--duration` seconds (default 90, maximum 300), then start it. Requires `--apply` and an interactive `yes` confirmation. |
| `idle_control.sh` | `benign` | 0 s | No action; record a quiet window (default 15 minutes). |
| `manual_traffic.sh` | `benign` | 900 s | Print numbered instructions for a large legitimate transfer from an admin peer; the operator presses Enter to mark start and end. |
| `manual_endpoint_change.sh` | `real` | 900 s | Print numbered instructions to move a phone from Wi-Fi to 4G; the operator presses Enter to mark start and end. |

`--settle SECONDS` is accepted by every scenario and defaults as in the table.
After the scenario ends the script waits for that settle time, printing the
remaining time every 60 seconds, so Wardbell's sliding 15 minute window and its
late reaction and resolution are captured. Ctrl-C (or TERM/HUP) during the wait
stops waiting and still collects the trace; interruption during the scenario
action itself still restores nginx and does not write a trace. The scenario
defaults can be overridden with `--settle 0`, for example for a fast idle
control.

Every script is a dry run by default; `--apply` is required to act, and a dry
run changes no service and writes no trace file. `--label real|benign` overrides
the scenario default. The run id is the UTC timestamp plus the scenario name.
The script refuses to run unless both `wardbell` and `openward` are active. Only
`systemctl stop nginx` and `systemctl start nginx` may use `sudo`; after nginx is
stopped a trap restores it on normal exit and on INT, TERM and HUP, including an
interrupted run. The scripts never write `/etc/wireguard/wg0.conf`, never touch
iptables, ufw or nftables, never call a mutating OpenWard API endpoint, and never
create or remove a peer.

At the end of an applied scenario the script writes
`~/wardbell-runs/<run id>.json` outside the repository. The JSON contains
`scenario`, `label`, `run_id`, `start`, `end` (UTC ISO, kept for compatibility
and equal to the scenario start and end), `start_unix`, `end_unix`,
`scenario_start`, `scenario_end`, `settle_seconds`, `collect_until`,
`collect_until_unix`, `git_sha`, `journal` (the `journalctl -u wardbell --since
--until` lines in the query window), `journal.entries`, and `prometheus` with
query_range responses at a 15 second step for `up`, `openward_service_up`,
`rate(openward_peer_receive_bytes_total[1m])`,
`rate(openward_peer_transmit_bytes_total[1m])` and
`increase(openward_peer_endpoint_changes_total[1m])`. Journal and Prometheus
queries cover `scenario_start` minus 120 seconds (pre-roll) to `collect_until`.
The `[1m]` rate window and all thresholds remain placeholders.
`PROMETHEUS_URL` defaults to `http://127.0.0.1:9090`. An interrupted run
restores nginx and does not write a trace unless the interrupt happens during
the settle wait; a settle interrupt still collects.

| Journal field | Meaning |
| :--- | :--- |
| `journal.lines` | Unchanged compatibility list of `journalctl -o cat` lines. |
| `journal.entries` | List of `{"ts": ..., "message": ...}` objects from `journalctl -u wardbell -o json`: `ts` is ISO 8601 UTC from `__REALTIME_TIMESTAMP`, `message` is `MESSAGE`. |

If `journalctl` exits non-zero or reports an access denial such as `No journal
files were opened due to insufficient permissions` or `not seeing messages from
other users`, the script exits non-zero, writes no trace file, and prints:
`journal illisible : lance via sg systemd-journal -c '...' ou reconnecte-toi apres usermod -aG systemd-journal`.
A readable but empty window still writes the trace and prints a warning on
stderr, because a short window can legitimately be empty.

Manual scenarios warn when the scenario window is shorter than 20 seconds,
because no action was probably recorded, and ask `keep this run? [y/N]`. Answer
`y` to continue with the settle and collection; any other answer discards the
run (no file is written).

`collect_only.sh --scenario NAME --label real|benign --start ISO --end ISO
[--settle S]` rebuilds a run file for an event that already happened, with the
same JSON layout and pre-roll query window. It is read-only: it does not check or
change service state, does not call `sudo`, and uses only `journalctl` and the
Prometheus API. `--settle` sets the recorded settle and `collect_until` is
`end + settle` (default 0).

Lateral-drop, mirror-drop and identity scenarios are in
`scripts/fault-injection/lab/` and use disposable lab peers, a server peer
included. See the attack lab section of [operations.md](operations.md).

`scripts/test-fault-injection.sh` runs the scripts locally with stubbed
`systemctl`, `sudo`, `curl`, `journalctl` and `sleep`; it checks that the dry
run has no side effect, inactive services are refused, `--apply` restarts nginx
on an interrupted run, the settle wait prints remaining time with a stubbed
sleep, an interrupted settle still writes the file, the short-window warning
keeps or discards the run, `collect_only.sh` rebuilds valid JSON without
touching services, and the run files are valid JSON.
