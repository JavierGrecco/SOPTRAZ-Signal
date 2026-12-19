# SOPTRAZ Signal

**Telemetry, evidence correlation and integration for technical operations.**

SOPTRAZ Signal is an independent companion layer designed to connect data producers and user-facing tools without coupling them to one another. It normalizes observations from SOPTRAZ Field and supported local PhoneBox agents, correlates them with explicit provenance, and publishes concise findings to dashboards such as PhoneBox.

> **Project status:** early implementation. The observation and fleet-summary contracts, strict validators, PhoneBox 0.11.7 loopback adapter, local `watch-phonebox` Node command, bounded in-memory cache, one-shot `publish-fleet` path and declarative PhoneBox widget package are implemented. A strict `signal.node-batch.v1` transport envelope, replay guards and a single-process file-backed replay checkpoint are implemented on `main`. A file-backed per-node credential registry now supports one-time 256-bit token issuance, rotation, revocation and constant-time verifier checks; only SHA-256 verifiers are persisted. A TLS-only Node ingest handler and `signal relay serve` command now exist on `main`. The server defaults to loopback, requires explicit `--allow-remote` for non-loopback binding, enforces bearer/device identity, body/concurrency/rate limits and persists replay position with observations before ACK. An optional HTTPS Node sender now exists behind explicit `--relay-url` and `--relay-token-file` flags; local NDJSON output remains enabled. The sender validates the Relay certificate, sends bearer-authenticated batches with session/sequence tracking and bounded retry, and refuses redirects. A deterministic local two-Node TLS integration test now exercises concurrent clients, per-device credentials/state isolation, cross-device authorization rejection and file-state recovery. A read-only Relay fleet projection now derives online (through 90s), stale (through 5m), offline (after 5m) and unknown states while preserving every metric value and timestamp. It joins the current Relay snapshot with the local credential registry: active enrolled devices that have never sent a batch appear as `unknown` with null `lastSeen` and empty metrics; revoked credentials are excluded. A periodic publisher can opt in with `signal relay serve --phonebox-publish`; it pushes the latest projection only to a PhoneBox Agent on Relay-host loopback (default 30-second refresh, 90-second push TTL). Publication is disabled by default, has no webhook key and is not a remote status endpoint. This is not live multi-machine certification. The optional bounded, single-process durable latest-snapshot outbox is proposed in draft Signal PR #20 and is not yet part of `main` or a release. There is still no remote enrollment API, tenant/organization authorization boundary, live deployment certification or multi-instance database; file stores remain single-process local checkpoints. The widget and Agent 0.11.7 path are not yet live-install-certified; no project reuse licence has been selected.

## Why Signal exists

SOPTRAZ Field is the technical diagnostic and evidence authority. PhoneBox is an optional observation surface and dashboard. Signal sits between them:

- **Ingest:** accept bounded, versioned observations and diagnostic evidence from supported sources.
- **Normalize:** preserve units, scope, timestamps, coverage, source identity and collection method.
- **Correlate:** compare only measurements that are semantically and temporally comparable; identify agreement, complementary evidence, gaps and conflicts.
- **Deliver:** publish an allow-listed fleet summary to PhoneBox or another future presentation adapter.

Signal is not a replacement for either project. It must remain useful when PhoneBox is not installed.

## Ecosystem

| Project | Owns | Does not own |
|---|---|---|
| [SOPTRAZ Field](https://github.com/JavierGrecco/SOPTRAZ) | Native diagnostics, technical reports, evidence, intervention context and verification | PhoneBox-specific presentation or relay credentials |
| **SOPTRAZ Signal** | Source adapters, transport, provenance, correlation, fleet aggregation and output adapters | Replacing diagnostic engines or claiming causality without evidence |
| [PhoneBox](https://github.com/ersinkoc/phonebox) | Its own readers/monitors, panel, widgets, notifications and local agent | SOPTRAZ diagnostic authority or Signal's evidence model |

## First integration design

```text
Each computer
  SOPTRAZ Field reports ───────┐
                               ├── Signal Node ──optional verified TLS + per-node credential──┐
  PhoneBox local /api/state ───┘                                                      │
                                                                                      ▼
                                                                    Signal Relay / Fleet State
                                                                                      │
                                                           local POST /api/push/<key>
                                                                                      ▼
                                                                    PhoneBox on relay host
                                                                                      │
                                                                         declarative widget
                                                                                      ▼
                                                                              Phone / Panel
```

Important boundaries:

- PhoneBox `GET /api/state` is read locally on the same computer by an optional adapter. It is a panel state contract, not a stable external schema; its root timestamp dates the frame, not the exact sample instant for every metric. Signal checks `GET /api/info` and refuses untested versions; the initial source-inspected pin is exactly `0.11.7`; live compatibility certification is still pending.
- The local adapter extracts only the `pc` fields it explicitly supports and the root observation timestamp. It drops every other state and info field. The SOPTRAZ adapter also supports explicit import of the independent `soptraz.telemetry.v1` snapshot or bounded NDJSON stream with `signal import-soptraz-telemetry`; device ID, platform and architecture must be supplied out-of-band. Import is local by default and does not execute SOPTRAZ. An operator can explicitly add `--relay-url` and a protected `--relay-token-file` to send one snapshot over verified HTTPS; for NDJSON, Signal validates/emits all snapshots locally and forwards only the newest complete snapshot because Relay retains latest state, not history.
- Remote Signal Nodes can opt in to authenticate to the Signal Relay with individual device credentials over verified TLS. They never receive PhoneBox's phone key or webhook key. Remote transmission is disabled by default; configure `watch-phonebox --relay-url ... --relay-token-file ...` explicitly. The Node batch contract and HTTPS transport are documented in [Relay protocol](docs/RELAY_PROTOCOL.md).
- The Relay is intended to send the aggregate to the PhoneBox agent on loopback. The webhook key is not needed for a local sender.
- PhoneBox declarative plugins have no network access or sidecar execution. Signal performs I/O; the plugin only renders a declared pushed value.
- A PhoneBox-derived metric and a SOPTRAZ-derived metric are not automatically independent evidence. Correlation rules must account for shared underlying OS APIs and collector families.

See [Product and community strategy](docs/strategy/PHONEBOX-FLEET-HISTORY.md), [Architecture](docs/ARCHITECTURE.md), [Local Node runbook](docs/NODE.md), [SOPTRAZ telemetry v1 adapter](docs/SOPTRAZ_TELEMETRY.md), [Upstream contract audit](docs/CONTRACT_AUDIT.md), [Integrations](docs/INTEGRATIONS.md), [Correlation model](docs/CORRELATION.md), [Security](docs/SECURITY.md), [PhoneBox integration](docs/PHONEBOX.md), [Relay protocol](docs/RELAY_PROTOCOL.md), [Relay deployment and rotation runbook](docs/RELAY_DEPLOYMENT.md), and the [PhoneBox widget install guide](docs/PHONEBOX_WIDGET.md).

## Current implementation

The repository currently provides:

- a versioned scalar Observation contract and strict Go validator;
- JSON Schemas for observations, findings, node batches and fleet summaries;
- a PhoneBox loopback client that checks the agent version (initial source-inspected pin: 0.11.7), applies response/time limits, refuses redirects and maps a conservative set of seven scalar metrics;
- a Signal Node command (`watch-phonebox`) with sequential configurable polling, a 256-observation in-memory latest-state cache, stale-sample rejection and self-contained NDJSON frames; optional verified HTTPS forwarding is disabled unless configured;
- a 20-second minimum polling interval; polling errors are written to stderr and do not emit a misleading frame;
- a typed fleet-summary contract and a loopback-only PhoneBox publisher client, wired to a one-shot single-host CLI lifecycle (90-second expiry, fixed key and bounded payload);
- a declarative PhoneBox plugin package that reads only the exact `soptraz.signal.fleet` push key, requests no PhoneBox state fields and renders pushed values as text;
- a strict `signal.node-batch.v1` decoder with a 1 MiB request cap, 256-observation limit, exact device binding, unique observation IDs, five-minute transport freshness window and 30-second clock-skew allowance;
- a bounded in-memory replay-ordering primitive plus a file-backed checkpoint for one Relay process; the file backend recovers after normal restarts but is not a distributed/transactional production replay boundary;
- a file-backed per-node credential lifecycle primitive: one-time 256-bit base64url tokens, SHA-256 verifiers at rest, rotation, revocation, constant-time hash comparison and a bounded single-process registry;
- a TLS-only Node ingest handler and a verified HTTPS Node sender with bearer authentication, URL/envelope identity binding, session/sequence tracking, bounded transient retries and strict ACK validation;
- an optional private per-Node outbox persists the latest complete snapshot before sending, coalesces newer samples during Relay outages, and clears only after a validated acknowledgement;
- a single-process Relay state snapshot that persists each device's replay position and bounded latest-observation set together before the HTTP handler sends a success ACK;
- a concurrent local two-Node TLS integration test for independent credentials, sequence/state isolation, cross-device route rejection and restart recovery;
- a read-only, sorted Relay fleet-summary projection joined with active credential inventory, including never-seen enrolled devices as unknown and excluding revoked credentials; freshness thresholds, metric value/timestamp preservation and fail-closed handling remain enforced;
- an opt-in Relay-to-PhoneBox publication loop that sends the latest fleet projection to the Relay host's loopback Agent on startup and at a bounded interval; failed pushes are logged and the next interval retries only the current latest snapshot;
- a privacy-filtered SOPTRAZ `pc-check --json` v1.4.0 importer that emits allow-listed summary observations and requires explicit read-only/inactive-network flags;
- tests covering unsupported versions, redirects, timestamps, privacy boundary and unknown values.

The current SOPTRAZ CLI exposes one-shot diagnostic commands such as `pc-check --json` and specialized reports. Signal imports bounded diagnostic snapshots; it does not run a full diagnostic every few seconds. `publish-fleet` collects a fresh local PhoneBox snapshot, imports a report supplied by the operator, builds one single-host summary and pushes it to PhoneBox on loopback. Its SOPTRAZ entry is explicitly marked as single-source diagnostic context; it does not compare memory values or claim corroboration. The PhoneBox 0.11.7 pin and plugin package remain source-inspected and are not live-integration-certified. See [PhoneBox widget install guide](docs/PHONEBOX_WIDGET.md).

## Development

Requires Go 1.27.4 (aligned with the current SOPTRAZ toolchain).

Pull-request CI gates run on Linux and Windows. macOS runs weekly (Monday 07:17 UTC), on manual workflow dispatch, and on pushes to `main`, so a busy macOS runner queue does not hold up ordinary PR validation.

```sh
go test ./...
go vet ./...
go run ./cmd/signal version
go run ./cmd/signal validate-observation examples/observation.phonebox.json
go run ./cmd/signal import-pc-check path/to/pc-check.json device-id-01
# Versioned read-only Field telemetry v1: one snapshot or a completed bounded NDJSON file:
go run ./cmd/signal import-soptraz-telemetry path/to/telemetry-snapshot.json device-id-01 linux amd64
go run ./cmd/signal import-soptraz-telemetry --ndjson path/to/telemetry.ndjson device-id-01 linux amd64
# Live Field telemetry bridge; Signal consumes NDJSON from stdin:
soptraz telemetry watch --interval 10s --format ndjson | go run ./cmd/signal watch-soptraz-telemetry --relay-url https://relay.example:8443 --relay-token-file ./node-device-id-01.credential.json --relay-ca-bundle ./relay-ca.pem --relay-outbox-file ./state/device-id-01.outbox.json device-id-01 linux amd64
go run ./cmd/signal watch-phonebox --device-id device-id-01 --interval 30s --once
go run ./cmd/signal publish-fleet --device-id device-id-01 --pc-check-report path/to/pc-check.json

# On the Relay host, while relay serve is stopped, issue a per-node token:
umask 077
go run ./cmd/signal relay credential enroll --state-file ./relay/credentials.json --device-id device-id-01 > ./node-device-id-01.credential.json
# Start TLS ingress on loopback only (default 127.0.0.1:8443); optional PhoneBox output is also loopback-only:
go run ./cmd/signal relay serve --credential-file ./relay/credentials.json --state-file ./relay/state.json --tls-cert ./tls/server.crt --tls-key ./tls/server.key --phonebox-publish --phonebox-port 8765 --phonebox-publish-interval 30s

# On the Node, explicitly enable verified HTTPS forwarding:
go run ./cmd/signal watch-phonebox --device-id device-id-01 --interval 30s --relay-url https://relay.example:8443 --relay-token-file ./node-device-id-01.credential.json --relay-ca-bundle ./relay-ca.pem --relay-outbox-file ./state/device-id-01.outbox.json

# Remote Relay binding requires --listen plus --allow-remote and firewall policy.
# Stop relay serve before local credential list/rotate/revoke commands; restart it afterwards.
```

The Field exporter from [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151) and the import/streaming adapters from [Signal PR #19](https://github.com/JavierGrecco/SOPTRAZ-Signal/pull/19) are merged into their respective `main` branches. Build from `main` to use the current commands; packaged stable releases are a separate release step. See [the Field telemetry runbook](docs/SOPTRAZ_TELEMETRY.md) for finite imports and [the Node guide](docs/NODE.md) for the live stdin-to-Relay bridge. With `--relay-outbox-file`, the streaming command persists its latest validated snapshot before sending, replaces it with newer snapshots during an outage, and removes it only after a valid ACK. This is latest-state delivery, not time-series history; see [Durable Node outbox](docs/NODE_OUTBOX.md).

Credential enrollment/rotation prints the newly issued bearer token once to standard output. Capture it through a protected file or secret manager; it is not recoverable from the credential file. Without `--relay-outbox-file`, the Node sender retries transient failures briefly and retries on the next successful polling cycle. With that option, the latest snapshot is also kept in a private, bounded local outbox until acknowledged. Do not paste it into tickets, logs or chat. Stop `relay serve` before running credential administration commands because the server holds the credential-store lock; restart it afterwards. The commands are local administration only and do not start a Relay listener.

## Project principles

1. **Source truth stays with the source.** Signal preserves provenance and never silently rewrites a source result.
2. **Unknown is not healthy.** Missing, unsupported, blocked, stale and partial data remain distinct.
3. **Correlation is not causation.** Findings explain what supports them and what remains unproven.
4. **No false independence.** Two adapters reading the same underlying counter do not count as two independent confirmations.
5. **Least privilege.** Per-node credentials, loopback-only PhoneBox access, bounded payloads and no remote command execution.
6. **Optional by design.** SOPTRAZ Field works without Signal; Signal works without PhoneBox; PhoneBox remains an upstream dependency, not a fork.

## License

No license has been selected for this repository yet. Until a license is added, do not assume permission to redistribute or reuse its code.
