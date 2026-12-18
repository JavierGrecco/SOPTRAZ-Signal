# Evidence and correlation model

## Purpose

Signal turns observations from separate producers into explainable findings. It does not convert every coincident pair of values into a diagnosis and does not infer causality from correlation.

## Observation requirements

Every observation records:

- asset identity (opaque, random device ID; optional display alias);
- producer, component, version and adapter version;
- metric name, scalar value, explicit unit and scope;
- availability, coverage and limitations;
- observed time, collection time, optional measurement window and sample count;
- collector family, measurement path and an explicit independence group.

One Observation is one scalar measurement for one asset, metric and scope. Diagnostic reports with rich nested evidence remain source-owned artifacts and are referenced by stable report/evidence IDs in future contracts; they are not flattened into arbitrary telemetry fields.

## Comparability gates

Two observations are comparable only when all of the following hold:

1. same asset identity;
2. same canonical metric or a reviewed conversion between metrics;
3. compatible unit after a documented conversion;
4. same scope (host vs process vs device must not be mixed);
5. compatible scope identity where the metric is scoped;
6. valid and sufficiently overlapping time windows;
7. both observations have usable availability and coverage states.

A CPU percentage at host scope is not comparable to a process CPU percentage. Disk activity is not evidence of disk health. High memory use alone is not memory pressure. A missing temperature is not zero degrees.

## Evidence relation

| Relation | Meaning |
|---|---|
| `corroborated` | Comparable observations support the same narrowly stated condition and come from independently established measurement groups. |
| `complementary` | Different signals add context to the same investigation but do not independently verify the same measurement. |
| `single-source` | Only one usable source supports the condition. |
| `conflicting` | Comparable observations disagree beyond their declared tolerance. The disagreement is preserved, not averaged away. |
| `partial` | Evidence exists but one or more comparability/coverage gates are incomplete. |
| `stale` | The evidence is older than the metric's allowed freshness window. |
| `unknown` | There is not enough valid evidence to make a supported statement. |

## Independence

A source's `independenceGroup` represents the underlying measurement path, not the brand or process name.

- Two wrappers around the same OS counter are one measurement family.
- A PhoneBox CPU percentage and a SOPTRAZ CPU percentage do not become two independent confirmations merely because they come from different applications.
- A diagnostic event log and a live CPU trend can be complementary evidence.
- If the underlying API cannot be identified, use `unknown`; do not count it as independent.
- Corroboration requires distinct, justified independence groups and explicit temporal/semantic comparability.

## Finding requirements

Every Finding includes the exact Observation IDs, rule ID/version, severity, evidence relation, qualitative confidence and limitations. The initial causal assessment is always `not-established` or `not-assessed`. A rule may report that two facts co-occur; it may not state that one caused the other without a separate causal method and evidence.

## First implementation strategy

Start with deterministic rules and fixtures. Do not start with an LLM deciding health. An LLM may later help phrase a validated Finding in plain language, but it must not change measurements, source status, confidence, severity or causal assessment.


## First executable rule: host memory usage

Rule `memory-usage.phonebox-soptraz` version `1.0.0` is the first deterministic cross-adapter comparison:

- PhoneBox `memory.used` in `GiB`.
- SOPTRAZ `system.memory.used_bytes` in bytes, converted using 1 GiB = 1,073,741,824 bytes.
- Host scope only, same opaque device ID and platform.
- Maximum observation age: 5 minutes by default.
- Maximum difference between source timestamps: 2 minutes by default.
- Future timestamps beyond 30 seconds are rejected as partial evidence.
- Measurement windows, when supplied, must overlap. A window supplied by only one source is insufficient.
- Default disagreement tolerance is max(0.25 GiB, 10% of the larger reading).

Outcomes are deliberately conservative:

- `corroborated` only when values are within tolerance, both observations declare complete coverage, and their non-unknown independence groups differ.
- `conflicting` when comparable values exceed tolerance. Severity is medium; confidence is reduced when coverage or independence is incomplete.
- `partial` when the values are close but coverage or independence is not enough, or any comparability gate fails.
- `single-source` when only one producer supplied the metric.
- `stale` when the available evidence exceeds the freshness limit.

The current PhoneBox and SOPTRAZ adapters both declare `independenceGroup: unknown`. Therefore, their real observations can currently produce a consistent-but-incomplete comparison or a conflict, but never an independent corroboration. Test fixtures with distinct groups exercise the positive branch; they are not a claim about actual collector independence.

Run the rule on a JSON array of validated Observation objects:

    go run ./cmd/signal correlate observations.json
    cat observations.json | go run ./cmd/signal correlate -

For deterministic replay, supply an evaluation clock:

    go run ./cmd/signal correlate --now 2026-12-18T10:00:00Z observations.json

Input is capped at 1 MiB and 256 observations. Unknown fields, invalid envelopes, duplicate observation IDs and trailing JSON are rejected. Findings retain the exact source observation IDs and rule version. Causality is always `not-established`; the rule reports agreement or disagreement, not a root cause.

This is one reviewed metric rule, not a general-purpose unit inference engine. No CPU, network, uptime, pressure or health comparisons are inferred.
