# Wardbell

Wardbell is the last guard before an alert reaches my phone. It watches OpenWard's own data, scores anything unusual, and asks an AI to separate real incidents from background noise before sending an email.

Status: design draft. No number in this document has been measured yet. Every threshold below is a placeholder that will be set from fault-injection runs.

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
  P --> D[Detectors and score]
  D -->|below low| I[Ignore]
  D -->|above high| M[Alertmanager]
  D -->|middle band| V[AI verifier]
  V -->|real, unsure or failed| M
  V -->|benign| S[Suppress and log]
  M --> E[Email]
```

Prometheus pulls `/metrics` from OpenWard every 15 seconds. It never receives pushed data. A small Wardbell service queries Prometheus on a timer, computes scores, and hands candidates to Alertmanager. Prometheus, Grafana and Alertmanager run in Docker next to OpenWard on the gateway.

## 4. Signals

The signals come from OpenWard's own zone rules, which define what normal looks like.

| # | Signal | Why it matters | Data |
|---|---|---|---|
| 1 | Mirror violation: drops on the servers-to-users rule increase | A legitimate server never starts a connection toward a user device | New: iptables drop counter per rule |
| 2 | Lateral attempts: drops on user-to-user or user-to-admin rules above that rule's normal rate | Looks like a scan from a user device | Same new counter |
| 3 | New endpoint: a peer handshakes from an address it has not used before | Possible stolen key | New: endpoint change counter per peer |
| 4 | Traffic spike: a peer's rx or tx far above its own last-hour average | Exfiltration, or a large download | Exists today |
| 5 | Down or silent: scrape failure, or an always-on peer silent too long | Service or tunnel failure | Exists today |

The exact list of firewall rules to count comes from `backend/src/services/configs.service.go` and is confirmed during the audit step.

## 5. Scoring

Each signal has a weight. The score is the sum of the weights of the signals that fired. Confidence is separate from severity: it grows with duration, number of affected peers and number of samples, so a single blip never sends an email.

Placeholder example, to be replaced by measured values:

| Signal | Weight |
|---|---|
| Mirror violation | 20 |
| Lateral attempts | 8 |
| New endpoint | 8 |
| Traffic spike | 5 |
| Down or silent | 10 |

Three bands:
- Score below the low threshold: ignored.
- Score at or above the high threshold: emailed directly, no AI. Signal 1 always lands here.
- In between: sent to the AI verifier.

The AI never touches the score. It cannot raise or lower severity.

Known harmless causes are filtered before scoring: a planned maintenance window, a peer marked as a laptop that sleeps, a peer flapping within a set bound.

## 6. AI verifier

Only middle-band candidates reach it.

Input is a typed summary of numbers only: signal names, zone names, rule names, counts, rates, durations. No peer names, no IP addresses, no log text. This keeps data private even with a hosted model, and leaves no free text for an attacker to inject instructions into.

Output is strict JSON. The model returns findings as booleans, which then pass through the same weight table as the detectors.

```json
{
  "verdict": "real | benign | unsure",
  "findings": [
    { "id": "scan_pattern", "present": true },
    { "id": "known_backup_window", "present": null }
  ],
  "could_not_verify": ["no baseline for this peer"]
}
```

Rules:
- `null` means unknown. `false` or `0` means measured and absent.
- Fail open: a timeout, an error, invalid JSON, an unknown finding id, or `unsure` all send the original alert unchanged.
- Shadow mode first: the verdict is logged but not acted on. The AI may only suppress an alert class after the evaluation shows it is safe for that class. Until then everything is sent.
- A call budget per decision. Any failure ends in "send".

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

## 8. Threat model

- Attacker text in peer names or logs: the model never sees it.
- A silenced real attack is the worst failure. Mitigations: fail open, shadow mode first, suppression only for classes proven safe, and the high band never goes through the AI.
- A stolen Wardbell credential: Wardbell has read-only access and cannot change the network.
- The SMTP password lives in an environment variable on the server, never in the repository.

## 9. Release plan

| Release | Content |
|---|---|
| v0.7.0 | Firewall drop counters and an endpoint change counter; `METRICS_TOKEN` bearer auth for `/metrics` in addition to the admin-zone source check; Docker Compose stack with Prometheus, Alertmanager and Grafana on host networking with loopback-only listeners; alert rules for all five signals with thresholds still placeholders. Rules are matched by source and destination range, so `wg0.conf` generation is unchanged. No AI. |
| v0.8.0 | Fault-injection scripts, recorded traces, deterministic CI gate, detectors and scoring for all five signals. |
| Later | AI verifier in shadow mode, evaluation of the three systems, fine-tuning if needed. |

## 10. Open questions

- Which firewall rules to count exactly, and whether per-rule counters are enough to tell a scan from noise.
- Which model to use for the prompted baseline.
- Normal rates per rule: to be measured on the live server before choosing thresholds.
