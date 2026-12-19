# SOPTRAZ Field telemetry adapter

**Input schema:** `soptraz.telemetry.v1`  
**Signal adapter:** `soptraz-telemetry-json`  
**State:** implemented on SOPTRAZ `main` and integrated in [PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151). Packaged stable releases are a separate release step.

## Commands

Import one pretty-printed snapshot:

~~~sh
signal import-soptraz-telemetry telemetry-snapshot.json device-01 linux amd64
~~~

Import a bounded NDJSON stream produced by `soptraz telemetry watch`:

~~~sh
signal import-soptraz-telemetry --ndjson telemetry.ndjson device-01 linux amd64
~~~

Optional explicit forwarding to a Signal Relay over verified HTTPS:

~~~sh
signal import-soptraz-telemetry --relay-url https://relay.example.test --relay-token-file /secure/path/device-01.token telemetry-snapshot.json device-01 linux amd64
~~~

For a private Relay CA, add `--relay-ca-bundle /secure/path/relay-ca.pem`. The Node token file must be a regular, non-symlink file; on Unix it must be private (mode `0600`). The command uses the existing per-device bearer credential and the Node Relay HTTPS client; it never uses PhoneBox keys. Forwarding is disabled unless `--relay-url` and `--relay-token-file` are both explicitly supplied. The importer also accepts `-` in place of the file path to read stdin. The `--ndjson` option must precede positional arguments. Output is a JSON array of validated `signal.observation.v1` records on stdout. Errors are written to stderr and no partial observation array is emitted for an invalid input. When Relay forwarding is explicitly enabled, the entire input is validated first and the JSON array is still emitted locally. A single JSON snapshot is sent as one batch. For NDJSON, every record is validated and emitted locally, but only the final (newest) complete snapshot is sent once; Signal Relay stores latest metric state and is not a time-series archive. NDJSON `generated_at` values must be monotonic. Relay forwarding also requires every metric timestamp in the newest snapshot to be no older than the Relay freshness window (5 minutes) and no more than 30 seconds in the future. A stale/future snapshot remains available in local stdout but is not forwarded.

## Live streaming into Relay

For a continuous Field stream, run both programs on the measured host and pipe SOPTRAZ stdout into Signal:

~~~sh
set -o pipefail
soptraz telemetry watch --interval 10s --format ndjson |
  signal watch-soptraz-telemetry \
    --relay-url https://relay.example.test \
    --relay-token-file /secure/path/device-01.token \
    --relay-ca-bundle /secure/path/relay-ca.pem \
    device-01 linux amd64
~~~

This is distinct from the finite `import-soptraz-telemetry --ndjson` command above. The streaming command reads stdin for an open-ended duration, validates one complete line (maximum 64 KiB) at a time, and emits one JSON-array observation batch per source snapshot. It does not accumulate the full stream in memory, impose a total-stream or record-count cap, launch SOPTRAZ, or write telemetry files.

When Relay flags are supplied, every fresh source snapshot is forwarded as its own `signal.node-batch.v1` batch using one Node client session and monotonically increasing sequence. A successful Relay acknowledgement advances the sequence. The command paces sends to at most one per second; SOPTRAZ Field watch has a 10-second minimum interval. Freshness rules remain 5 minutes old / 30 seconds future. A stale sample is still emitted locally but causes the streaming command to stop without forwarding that sample. A network failure after bounded sender retries stops the stream unless the optional `--relay-outbox-file` is configured. With the outbox, the latest complete snapshot remains on local disk, newer snapshots replace older pending data, and the stream continues emitting local NDJSON. If input ends with an unacknowledged snapshot, the command exits non-zero and leaves the outbox for the next run. This behavior is proposed in draft Signal PR #20; it is not yet in the stable release. Without Relay flags, this command is a local NDJSON-to-observation converter and performs no network I/O. Ctrl+C stops the pipeline.

The exporter and streaming consumer are both still proposed development-branch PRs (#151 and #19); this exact pipeline is not available in stable released binaries until both are merged and released.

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

The adapter cross-checks those semantics against the explicitly supplied platform: Windows/macOS snapshots must mark `system.process.count` and `system.uptime_seconds` as `unsupported`; Linux snapshots must not mark those metrics `unsupported` (they may still be `unavailable` when collection fails). Other metrics cannot claim platform `unsupported` in this v1 exporter. These values remain null observations. CPU core counts describe topology, not CPU utilization. A single snapshot does not establish sustained resource pressure.

## Operational boundaries

This is an explicit import command. It does not execute SOPTRAZ, invoke a shell, scan the machine, write files or generate findings. Without the optional Relay flags it performs no network I/O and writes only the observation array to stdout. With Relay forwarding enabled, it sends one complete snapshot over verified HTTPS to the configured Relay using the matching device credential. It does not submit to PhoneBox or persist observations on the Node.

The upstream export is a distinct low-impact collector and must not be confused with `pc-check --json`, which remains a one-shot diagnostic report. Do not schedule repeated `pc-check` executions as a telemetry source. Neither this adapter nor the v1 export declares device health or causality.
