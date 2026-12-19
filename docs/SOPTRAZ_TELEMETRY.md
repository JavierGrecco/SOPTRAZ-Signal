# SOPTRAZ Field telemetry adapter

**Input schema:** `soptraz.telemetry.v1`  
**Signal adapter:** `soptraz-telemetry-json`  
**State:** implemented on the development branch. The upstream exporter is proposed in [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151), which remains open and unmerged.

## Commands

Import one pretty-printed snapshot:

~~~sh
signal import-soptraz-telemetry telemetry-snapshot.json device-01 linux amd64
~~~

Import a bounded NDJSON stream produced by `soptraz telemetry watch`:

~~~sh
signal import-soptraz-telemetry --ndjson telemetry.ndjson device-01 linux amd64
~~~

The importer also accepts `-` in place of the file path to read stdin. The `--ndjson` option must precede positional arguments. Output is a JSON array of validated `signal.observation.v1` records on stdout. Errors are written to stderr and no partial observation array is emitted for an invalid input.

## Identity and platform metadata

The source snapshot intentionally contains no hostname, serial number or device identifier. The importer therefore requires all asset metadata as explicit arguments:

- `device-id`: opaque identifier already assigned by the operator or trusted inventory.
- `platform`: one of `windows`, `linux` or `darwin`.
- `architecture`: explicit architecture token, for example `amd64` or `arm64`.

Signal does not infer asset identity from the computer running the importer and does not add a host fingerprint. These arguments must refer to the computer that produced the source snapshot.

## Validation and bounds

The adapter is independent of SOPTRAZ Go packages. It has its own v1 DTO and validates the public JSON contract before creating observations. It rejects:

- unknown schema versions, unknown JSON fields and trailing JSON documents;
- missing, duplicate-by-order, reordered or incomplete metric entries;
- wrong metric names, units or non-host scope;
- missing or non-UTC timestamps, and metric timestamps later than `generated_at`;
- missing or true `mutations_applied`;
- availability/value mismatches, non-numeric counters, negative counters and percentages outside 0–100;
- a `collection_status` inconsistent with the individual metric availability values.

Resource bounds are 64 KiB per snapshot, 64 KiB per NDJSON record, 2 MiB per NDJSON stream and 256 records per import. Blank NDJSON lines are rejected.

## Observation mapping

Every one of the 11 v1 metrics becomes one host-scoped Signal observation. The adapter preserves the metric name, numeric value, unit, availability and individual `observed_at` timestamp. The import time is recorded separately as `collectedAt`. An unavailable or unsupported source metric remains `null`; it is never converted to zero.

The source-wide collection status maps to observation coverage: `ok` becomes complete, `partial` becomes partial and `unavailable` becomes unknown. All observations declare SOPTRAZ Field telemetry provenance and retain an unknown independence group; metrics from one snapshot are not treated as independent corroboration.

On Windows and macOS, the current upstream v1 exporter marks Linux-only process-count and uptime metrics as unsupported. They remain null observations. CPU core counts describe topology, not CPU utilization. A single snapshot does not establish sustained resource pressure.

## Operational boundaries

This is an explicit local import command. It does not execute SOPTRAZ, invoke a shell, scan the machine, write files, open network connections, submit data to Relay or PhoneBox, persist observations, or generate findings. The JSON array must be passed to a separate, explicitly configured Signal workflow by the operator.

The upstream export is a distinct low-impact collector and must not be confused with `pc-check --json`, which remains a one-shot diagnostic report. Do not schedule repeated `pc-check` executions as a telemetry source. Neither this adapter nor the v1 export declares device health or causality.
