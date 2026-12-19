# Local Signal Node

This is the runnable Node path. `watch-phonebox` polls the local PhoneBox Agent and emits validated Observation snapshots. By default, it only writes local NDJSON; optional verified HTTPS forwarding is enabled only when `--relay-url` and `--relay-token-file` are supplied. `publish-fleet` performs one explicit local publish after importing a supplied SOPTRAZ report. Neither command executes SOPTRAZ or persists telemetry history to disk.

## Requirements

- Go 1.27.4.
- PhoneBox Agent running on the same computer, listening on loopback.
- The initial compatibility allow-list is exactly PhoneBox Agent 0.11.7. This version has been source-inspected, but a live 0.11.7 end-to-end run and sanitized fixture are still outstanding.
- An opaque device identifier assigned by the operator.

The PhoneBox adapter connects only to 127.0.0.1. It checks the version endpoint before requesting state and refuses any version outside the allow-list. PhoneBox uses the port saved in its local settings (8765 by default); Signal does not read PhoneBox config.json. When the saved port is custom, pass the same value with `--port`.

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

The Node continues to emit local NDJSON while forwarding. Collection/write errors go to stderr. A transient Relay failure is retried briefly; in continuous mode the next polling cycle tries the current snapshot again. There is no persistent offline queue or historical replay across process restarts, so samples collected while disconnected are not retained as a backlog. A one-shot `--once` run exits non-zero after a send failure, but the local NDJSON frame has already been written.

For Relay-side certificate provisioning, remote listener setup, per-Node enrollment, and credential/TLS rotation, follow the [Relay deployment and rotation runbook](RELAY_DEPLOYMENT.md). The repository also includes a deterministic local two-Node TLS integration test; it does not replace validation from two physical machines.

## One-shot local fleet publish

With PhoneBox Agent 0.11.7 running on the same computer and a SOPTRAZ report generated separately, run:

    go run ./cmd/signal publish-fleet --device-id workstation-01 --pc-check-report ./pc-check.json

Use `--pc-check-report -` to read the explicitly supplied report from stdin. Optional flags are `--port`, `--platform` and `--architecture`. The command first validates/imports the report, reads one fresh PhoneBox sample over loopback, checks that the supplied device ID, platform and architecture metadata match, builds a bounded `signal.fleet.v1` summary and publishes it to `soptraz.signal.fleet` with a 90-second TTL. A successful HTTP acknowledgement is required before the command reports success.

The match is an operator-supplied identity label plus platform/architecture consistency; it is not cryptographic proof of physical device identity. The report remains a one-shot snapshot with its own observation timestamp. The generated finding is only `diagnostic-context`, `single-source`, unknown severity and not-rated confidence. It does not compare PhoneBox and SOPTRAZ memory readings, claim corroboration or infer a cause. No SOPTRAZ diagnostic is launched by Signal.

The Node can now optionally forward snapshots to the TLS Relay. This sender is development-stage: no persistent offline queue, no retry across process restarts, no central enrollment API and no live multi-node certification. The credential and Relay state stores remain single-process file stores. The PhoneBox 0.11.7 live compatibility test remains a release gate.

## Output contract

Stdout is newline-delimited JSON. Each line is one complete JSON array of the current in-memory observations, not one metric per line. A consumer can parse each line independently. Stderr receives transient collection errors; failed polls do not emit a new frame. In continuous mode, a transient source error is logged and the next poll is still attempted.

Each successful poll replaces the latest value for the corresponding device, product, adapter and metric key. The store validates a batch before applying any part of it, rejects older samples, returns deterministic sorted snapshots and is capped at 256 observations.

The watch cache is in-memory only. It is not durable, it is lost on restart, and it does not currently apply an expiry policy to retained values. A consumer should use the last successful frame time to decide whether a Node is stale. The current implementation includes a one-shot single-host fleet summary and local PhoneBox push, plus an opt-in HTTPS Relay sender and TLS ingest path. Multi-node deployment, fleet/offline derivation, multi-instance storage and live end-to-end certification remain pending.

## Data and safety boundaries

The Node reads only the allow-listed PhoneBox pc values: CPU utilization and temperature, RAM used and total, network download and upload rates, and uptime. PhoneBox's SystemMonitor publishes these values on its own one-second loop; RAM is rounded to 0.1 GiB and network rates are bytes per second. The root /api/state.ts value is generated when the response is assembled, not when the cached pc metrics were sampled. Signal therefore uses its collection time as an explicit timestamp proxy and checks pc.runId + pc.seq so an unchanged sample is not emitted as fresh evidence.

It does not read PhoneBox credentials, host name, disks, GPU names, events, rules, media or privacy fields. Network rates preserve the adapter's known freshness limitation. Missing CPU values remain unknown rather than being converted to zero.

This command never launches the SOPTRAZ pc-check diagnostic. SOPTRAZ reports remain explicit one-shot imports through signal import-pc-check; repeated heavy diagnostics are not a telemetry polling mechanism.
