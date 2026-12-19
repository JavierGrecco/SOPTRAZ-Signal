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

## Current adapter constraints

The current SOPTRAZ and PhoneBox adapters do not yet form a correlation engine. Their mappings must be normalized conservatively before any future rule compares them:

- SOPTRAZ pc-check schema 1.4.0 exposes memory used bytes as an unsigned integer when the source field is present, plus used percent. Its report-level generated_at is not the sampling timestamp for each module. The Signal importer marks these observations as partial coverage and independence unknown.
- PhoneBox Agent 0.11.7 exposes pc.ramUsedGb and pc.ramTotalGb in binary GiB, rounded to one decimal place. Its pc.runId and pc.seq identify the current SystemMonitor sample, but no exact sample timestamp is exposed. The root /api/state ts is generated while the response is assembled, so Signal uses its own collection time only as a timestamp proxy and refuses to emit a repeated or regressing sample as fresh evidence.
- The current memory fields are not identical canonical paths: SOPTRAZ system.memory.used_bytes is bytes; PhoneBox memory.used is rounded GiB. A future comparison must explicitly convert GiB to bytes and account for PhoneBox's 0.1 GiB rounding. Exact equality is not a valid rule.
- SOPTRAZ pc-check remains a one-shot diagnostic report; PhoneBox is a cached live SystemMonitor sample. Neither adapter establishes independent measurement groups today. Both use independenceGroup=unknown, so no present or future finding may call this pair corroborated without new source evidence and an explicit independence review.

These constraints are part of the data contract, not optional explanatory text. A rule that cannot satisfy them must return partial, complementary, single-source or unknown rather than corroborated.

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
