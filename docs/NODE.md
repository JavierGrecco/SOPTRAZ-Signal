# Local Signal Node

This is the runnable Node path. `watch-phonebox` polls the local PhoneBox Agent and emits validated Observation snapshots. By default, it only writes local NDJSON; optional verified HTTPS forwarding is enabled only when `--relay-url` and `--relay-token-file` are supplied. `publish-fleet` performs one explicit local publish after importing a supplied SOPTRAZ report. `import-soptraz-telemetry` is a separate one-shot adapter for the small `soptraz.telemetry.v1` Field export; it can optionally forward the newest complete snapshot to Relay. None of these commands executes a SOPTRAZ diagnostic or maintains a durable telemetry history.

## Requirements

- Go 1.27.5 (native `darwin/arm64` is supported).
- PhoneBox Agent running on the same computer, listening on loopback.
- The source-reviewed compatibility allow-list contains PhoneBox Agent 0.11.7 and 0.11.8. Neither has been live-certified against an installed Agent. The 0.11.8 PC fields used by Signal are unchanged from 0.11.7; its newly added optional battery field is ignored.
- On Windows/Linux Agent 0.11.8, local requests from another OS account are refused. The Node/companion must run as the same OS user as PhoneBox Agent; do not use a separate Relay service account to read or push to the local Agent.
- An opaque device identifier assigned by the operator.

The PhoneBox adapter connects only to 127.0.0.1. It checks the version endpoint before requesting state and refuses any version outside the allow-list. This is the local collector path; the long-running per-host history companion is still planned in [issue #31](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/31). PhoneBox uses the port saved in its local settings (8765 by default); Signal does not read PhoneBox config.json. When the saved port is custom, pass the same value with `--port`.

On macOS Apple silicon, Go reports `darwin/arm64`; the default platform and architecture values are detected by Signal. PhoneBox's current installer supports Apple silicon and Intel Macs. Run the companion as your normal logged-in user (not with `sudo`). On macOS, Agent 0.11.8 did not change the local-peer account check; on Windows/Linux 0.11.8, local calls must be made by the same OS user as the Agent.

## Run one frame

    go run ./cmd/signal watch-phonebox --device-id workstation-01 --once

A successful run writes one JSON array containing the seven allow-listed PhoneBox observations. A failed request exits non-zero and writes its error to stderr.

## Poll continuously

    go run ./cmd/signal watch-phonebox --device-id workstation-01 --interval 30s

The first poll happens immediately. Later polls are sequential and use the configured interval. The default is 30 seconds; the accepted range is 20 seconds to 1 hour. PhoneBox's state read marks the panel as recently reading PC metrics for a 15-second GPU-demand window; the larger minimum avoids Signal itself keeping that window continuously active. Press Ctrl+C to stop cleanly.

Optional flags:

- --port: local PhoneBox Agent port (default 8765). It must follow PhoneBox's own `AgentEndpoint.Valid` rule: 1024–65535, excluding browser-blocked ports such as 6000 and 10080.
- --platform: asset platform (detected by default; Darwin is normalized to macos).
- --architecture: asset architecture (detected by default).
- --interval: poll interval (default 30s).
- --once: collect a single frame and exit.

## Optional HTTPS Relay forwarding

Remote transmission is disabled by default. To enable it, the operator must provision a per-node credential and explicitly provide the HTTPS Relay origin and token file.

On the Relay host, stop `relay serve` first because it holds the credential-store lock. Create a private token file from the one-time enrollment JSON:

```sh
umask 077
go run ./cmd/signal relay credential enroll --state-file ./relay/credentials.json --device-id workstation-01 > ./workstation-01.credential.json
```

Start `relay serve` with a certificate whose SAN matches the Relay DNS name or IP. The listener defaults to loopback; a remote interface requires an explicit `--listen` and `--allow-remote`, plus a firewall rule and certificate trust setup.

On the Node, use the enrollment file and the Relay CA bundle when the certificate is signed by a private CA:

```sh
go run ./cmd/signal watch-phonebox \
  --device-id workstation-01 \
  --interval 30s \
  --relay-url https://relay.example:8443 \
  --relay-token-file ./workstation-01.credential.json \
  --relay-ca-bundle ./relay-ca.pem
```

For a publicly trusted certificate, omit `--relay-ca-bundle`. The sender checks the certificate and hostname against system roots (plus the optional CA bundle), disables HTTP proxies and redirects, sends the bearer token only in the Authorization header, and checks the Relay ACK's device ID and sequence. The token file must be a regular non-symlink file; on Unix it must not be group/world accessible (use mode 0600), and on Windows protect it with filesystem ACLs. The enrollment JSON's `deviceId` must match `--device-id`.

The Node continues to emit local NDJSON while forwarding. Collection/write errors go to stderr. A transient Relay failure is retried briefly; in continuous mode the next polling cycle tries the current snapshot again. Without `--relay-outbox-file`, there is no persistent offline queue across restarts. With that explicit option, a private local file keeps only the latest complete snapshot, replaces it with newer polls during an outage, and is cleared only after a validated Relay ACK. This is not historical replay; see [Durable Node outbox](NODE_OUTBOX.md). A one-shot `--once` run exits non-zero after a send failure, but the local NDJSON frame has already been written.

For Relay-side certificate provisioning, remote listener setup, per-Node enrollment, and credential/TLS rotation, follow the [Relay deployment and rotation runbook](RELAY_DEPLOYMENT.md). The repository also includes a deterministic local two-Node TLS integration test; it does not replace validation from two physical machines.

## SOPTRAZ Field telemetry v1

This path consumes the separate, low-impact `soptraz.telemetry.v1` export. It is not the `pc-check --json` diagnostic and does not launch SOPTRAZ. The exporter command was integrated by [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151), and the Signal importer/stream adapter by [Signal PR #19](https://github.com/JavierGrecco/SOPTRAZ-Signal/pull/19). Both are merged into their respective `main` branches, so build from `main` to use them. Packaged stable releases have not yet been published.

Create one snapshot on the computer being measured:

```sh
soptraz telemetry snapshot --json > telemetry-snapshot.json
```

For a finite sampling window, record NDJSON and stop the watcher with Ctrl+C before importing:

```sh
soptraz telemetry watch --interval 10s --format ndjson > telemetry.ndjson
# after stopping the watch:
signal import-soptraz-telemetry --ndjson telemetry.ndjson workstation-01 linux amd64
```

The simplest one-shot path can pipe a fresh snapshot directly into Signal on the same computer. Add Relay flags only when that Node should transmit to the configured Relay:

```sh
soptraz telemetry snapshot --json | signal import-soptraz-telemetry \
  --relay-url https://relay.example.internal:8443 \
  --relay-token-file ./workstation-01.credential.json \
  --relay-ca-bundle ./relay-ca.pem \
  - workstation-01 linux amd64
```

For a publicly trusted Relay certificate, omit `--relay-ca-bundle`. Without both `--relay-url` and `--relay-token-file`, the importer performs no network I/O. The token must be the credential for this exact device ID; use the regular non-symlink file and permissions described above (0600 on Unix, restrictive ACLs on Windows). It never uses PhoneBox credentials.

The device ID, platform and architecture are explicit positional arguments and must describe the source computer that produced the snapshot, not a different machine that happens to run the importer. Do not infer or reuse identity labels without checking your asset inventory.

For an NDJSON file, `import-soptraz-telemetry --ndjson` validates the complete bounded stream first (maximum 2 MiB and 256 records), preserves every sample locally, and forwards only its final complete snapshot because Relay stores latest state rather than time-series history. Forwarding requires every metric to be fresh (no more than 5 minutes old and no more than 30 seconds in the future). If the final sample is stale or future-dated, local output is still written, Relay forwarding is skipped and the command exits non-zero. This finite-file importer does not tail a live process.

For continuous telemetry, pipe the Field watch process into the separate streaming command:

```sh
set -o pipefail
soptraz telemetry watch --interval 10s --format ndjson |
  signal watch-soptraz-telemetry \
    --relay-url https://relay.example.internal:8443 \
    --relay-token-file ./workstation-01.credential.json \
    --relay-ca-bundle ./relay-ca.pem \
    workstation-01 linux amd64
```

This runs both processes on the measured computer; Signal does not spawn SOPTRAZ. The streaming command validates and emits each complete source snapshot locally, then sends that snapshot as its own Relay batch with an increasing sequence in one Node session. The same per-device token, verified TLS and 5-minute/30-second freshness limits apply. It paces forwarding to at most one batch per second, comfortably below the Relay's default rate limit. Stop the pipeline with Ctrl+C. Without `--relay-outbox-file`, a transport failure after bounded retries stops the stream. With that option, the latest validated snapshot is retained locally, newer samples coalesce it while Relay is down, and the stream continues producing local NDJSON. If the stream ends with a pending snapshot it exits non-zero and leaves the file for the next run. Relay retains only each metric's latest value, not a time-series history.

## One-shot local fleet publish

With a PhoneBox Agent version explicitly allow-listed by Signal running on the same computer and a SOPTRAZ report generated separately, run:

    go run ./cmd/signal publish-fleet --device-id workstation-01

A SOPTRAZ Field report is optional. To add its diagnostic context explicitly:

    go run ./cmd/signal publish-fleet --device-id workstation-01 --pc-check-report ./pc-check.json

When `--pc-check-report` is omitted, the command uses PhoneBox alone and publishes seven allow-listed host metrics with no diagnostic finding. When supplied, the report is validated and added as optional single-source context for the same device; Signal does not claim corroboration. Optional flags are `--port`, `--platform` and `--architecture`. In both modes the command reads one fresh PhoneBox sample over loopback, builds a bounded `signal.fleet.v1` summary and publishes it to `soptraz.signal.fleet` with a 90-second TTL. A successful HTTP acknowledgement is required before the command reports success.

The match is an operator-supplied identity label plus platform/architecture consistency; it is not cryptographic proof of physical device identity. The report remains a one-shot snapshot with its own observation timestamp. The generated finding is only `diagnostic-context`, `single-source`, unknown severity and not-rated confidence. It does not compare PhoneBox and SOPTRAZ memory readings, claim corroboration or infer a cause. No SOPTRAZ diagnostic is launched by Signal.

The Node can optionally forward snapshots to the TLS Relay. The optional latest-snapshot outbox from Signal PR #20 is merged into `main`; it persists one complete snapshot before sending, coalesces newer snapshots during an outage and clears only after a validated ACK. The Relay also has an opt-in PostgreSQL runtime with server-owned tenant/team/device records, transactional ingest, device self-history, one-off CLI enrollment/credential lifecycle and a one-off retention purge. This is not yet a complete operator-facing multi-tenant fleet service: there is no human/operator authentication or enforced team/fleet authorization API, two-Relay PostgreSQL concurrency is not certified, backup/restore and file-to-PostgreSQL migration drills remain outstanding, and live multi-machine deployment is not certified. File-backed Relay mode remains a single-process pilot. Live integration tests for both allow-listed PhoneBox Agent versions (0.11.7 and 0.11.8) remain separate release gates.

## Output contract

Stdout is newline-delimited JSON. Each line is one complete JSON array of the current in-memory observations, not one metric per line. A consumer can parse each line independently. Stderr receives transient collection errors; failed polls do not emit a new frame. In continuous mode, a transient source error is logged and the next poll is still attempted.

Each successful poll replaces the latest value for the corresponding device, product, adapter and metric key. The store validates a batch before applying any part of it, rejects older samples, returns deterministic sorted snapshots and is capped at 256 observations.

The watch cache is in-memory only. It is not durable, it is lost on restart, and it does not currently apply an expiry policy to retained values. A consumer should use the last successful frame time to decide whether a Node is stale. The current `main` branch includes the one-shot single-host fleet summary, local PhoneBox push, opt-in HTTPS Relay sender, TLS ingest, a durable latest-snapshot outbox and an opt-in PostgreSQL backend for shared transactional ingest and device history. The planned PhoneBox-first per-host history companion is tracked in [issue #31](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/31). Physical multi-machine deployment, multi-Relay concurrency certification, operator/team authorization, backup/restore and live PhoneBox compatibility validation remain pending.

## Data and safety boundaries

The Node reads only the allow-listed PhoneBox pc values: CPU utilization and temperature, RAM used and total, network download and upload rates, and uptime. PhoneBox's SystemMonitor publishes these values on its own one-second loop; RAM is rounded to 0.1 GiB and network rates are bytes per second. The root /api/state.ts value is generated when the response is assembled, not when the cached pc metrics were sampled. Signal therefore uses its collection time as an explicit timestamp proxy and checks pc.runId + pc.seq so an unchanged sample is not emitted as fresh evidence.

It does not read PhoneBox credentials, host name, disks, GPU names, events, rules, media or privacy fields. Network rates preserve the adapter's known freshness limitation. Missing CPU values remain unknown rather than being converted to zero.

This command never launches the SOPTRAZ pc-check diagnostic. SOPTRAZ reports remain explicit one-shot imports through signal import-pc-check; repeated heavy diagnostics are not a telemetry polling mechanism.
