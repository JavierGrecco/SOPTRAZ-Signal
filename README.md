# SOPTRAZ Signal

**Persistent PC history and fleet context for PhoneBox, with optional SOPTRAZ Field enrichment.**

SOPTRAZ Signal is an independent, self-hostable history service being developed first for PhoneBox users. The current code can read a bounded set of local PhoneBox PC observations, forward them to Signal Relay and persist device-scoped history in PostgreSQL. The planned PhoneBox experience—a same-user local companion plus a declarative fleet-history widget—will present authorized historical summaries without making PhoneBox the database. SOPTRAZ Field and other sources can add deeper diagnostic context, but are not required for this core workflow.

> **Project status:** early implementation / controlled pilot, not production-certified. The repository includes the versioned Observation/Finding/Node Batch/Fleet Summary contracts, SOPTRAZ and PhoneBox adapters, optional verified-HTTPS Node forwarding, a durable latest-snapshot Node outbox, file-backed single-process pilot mode, and an opt-in PostgreSQL runtime. PostgreSQL currently provides server-owned tenant/team/device records, credential lifecycle administration, tenant RLS, transactional ingest, device-scoped self-history and a bounded one-off physical retention purge. It does **not** yet provide human/operator authentication, enforced team/fleet RBAC APIs, PostgreSQL team/fleet projections, two-Relay concurrency certification, scheduled retention, tested backup/restore or file-store migration, live multi-machine certification, independent security review or a stable packaged release. PhoneBox Agent 0.11.7 and 0.11.8 are source-reviewed and allow-listed, but neither is live-integration-certified. On Windows/Linux, 0.11.8 callers must run as the same OS user as Agent; macOS's LocalPeer behaviour was unchanged in 0.11.8. No project reuse licence has been selected.

## Why Signal exists

PhoneBox already owns the live monitoring and panel experience. Signal fills the longer-term gap: **persisting allow-listed PC observations across time and computers, then showing that history inside PhoneBox**.

- **PhoneBox first:** primary input and presentation surface for the first customer workflow.
- **Signal owns history:** authenticated collection, durable observations, retention, bounded history queries and a local per-host bridge.
- **Field as enrichment:** SOPTRAZ Field can later add technical reports, event context and deeper diagnostics, but it is not required for PC history.
- **Independent by design:** PhoneBox keeps working with Signal disabled; Signal keeps its own API, history and CLI if PhoneBox is not installed.

Signal does not replace PhoneBox's live readers, widgets, automation or controls, and does not become an RMM or general-purpose observability platform.

## Ecosystem

| Project | Owns | Does not own |
|---|---|---|
| [PhoneBox](https://github.com/ersinkoc/phonebox) | Live readers/monitors, panel, widgets, notifications, controls and local Agent | Durable cross-device Signal history or Signal's evidence model |
| **SOPTRAZ Signal** | PhoneBox-first persistent history, authenticated transport, provenance, retention and bounded local presentation bridge | Replacing PhoneBox's live UX or diagnostic engines |
| [SOPTRAZ Field](https://github.com/JavierGrecco/SOPTRAZ) | Optional native diagnostics, technical reports, evidence, intervention context and verification | PhoneBox-specific presentation or Signal history storage |

## PhoneBox-first target data flow

The local resident companion and historical fleet widget in this diagram are planned work, not shipped features. Each PhoneBox source host will run an Edge Companion to send its local PC observations; a selected PhoneBox display host will run a Display Bridge to query its authorized device/team history and push the bounded result locally. They may share one executable but use separate credentials. Today, the Node reader, verified-TLS forwarding, PostgreSQL device history and one-shot local fleet-summary push exist; there is no per-host history bridge or PhoneBox historical chart yet.

```text
Each PhoneBox host
  PhoneBox Agent ──loopback /api/state──> Signal local companion
                                              │
                                              │ verified TLS + per-device credential
                                              ▼
                                     Signal Relay + PostgreSQL history
                                              ▲
                                              │ scoped read-only history query
                                              │
  PhoneBox Agent <──loopback /api/push/key── Signal local companion
          │
          ▼
  declarative PhoneBox widget → phone / browser panel

Optional enrichment: SOPTRAZ Field report/telemetry → Signal
```

Important boundaries:

- PhoneBox `GET /api/state` is the primary first-party Signal source and is read locally on the same computer by an opt-in adapter. It is a panel state contract, not a stable external schema; its root timestamp dates the frame, not the exact sample instant for every metric. Signal checks `GET /api/info` and refuses untested versions; the source-reviewed allow-list contains exactly `0.11.7` and `0.11.8`; live compatibility certification is still pending.
- The local adapter extracts only the `pc` fields it explicitly supports and the root observation timestamp. It drops every other state and info field. The SOPTRAZ adapter also supports explicit import of the independent `soptraz.telemetry.v1` snapshot or bounded NDJSON stream with `signal import-soptraz-telemetry`; device ID, platform and architecture must be supplied out-of-band. Import is local by default and does not execute SOPTRAZ. An operator can explicitly add `--relay-url` and a protected `--relay-token-file` to send one snapshot over verified HTTPS; for NDJSON, Signal validates/emits all snapshots locally and forwards only the newest complete snapshot because Relay retains latest state, not history.
- Remote Signal Nodes can opt in to authenticate to the Signal Relay with individual device credentials over verified TLS. They never receive PhoneBox's phone key or webhook key. Remote transmission is disabled by default; configure `watch-phonebox --relay-url ... --relay-token-file ...` explicitly. The Node batch contract and HTTPS transport are documented in [Relay protocol](docs/RELAY_PROTOCOL.md).
- The planned historical bridge is per-host and local: the companion runs under the same OS account as PhoneBox Agent and pushes through loopback. PhoneBox Agent 0.11.8 adds a Windows/Linux local-peer restriction, so a central Relay service under another account must not write directly to the Agent. The legacy direct Relay push is safe only where the deployed Agent's local access policy and process identity permit it.
- PhoneBox declarative plugins have no network access or sidecar execution. Signal performs I/O; the plugin only renders a declared pushed value.
- A PhoneBox-derived metric and a SOPTRAZ-derived metric are not automatically independent evidence. Correlation rules must account for shared underlying OS APIs and collector families.

See [Product positioning and market strategy](docs/strategy/PRODUCT_POSITIONING.md), [Product and community strategy](docs/strategy/PHONEBOX-FLEET-HISTORY.md), [Architecture](docs/ARCHITECTURE.md), [Local Node runbook](docs/NODE.md), [macOS Apple-silicon local test](docs/LOCAL_TEST_MACOS.md), [SOPTRAZ telemetry v1 adapter](docs/SOPTRAZ_TELEMETRY.md), [Upstream contract audit](docs/CONTRACT_AUDIT.md), [Integrations](docs/INTEGRATIONS.md), [Correlation model](docs/CORRELATION.md), [Security](docs/SECURITY.md), [PhoneBox integration](docs/PHONEBOX.md), [Relay protocol](docs/RELAY_PROTOCOL.md), [Relay deployment and rotation runbook](docs/RELAY_DEPLOYMENT.md), and the [PhoneBox widget install guide](docs/PHONEBOX_WIDGET.md).

## Current implementation

The repository currently provides:

- a versioned scalar Observation contract and strict Go validator;
- JSON Schemas for observations, findings, node batches and fleet summaries;
- a PhoneBox loopback client that checks the agent version (source-reviewed allow-list: 0.11.7 and 0.11.8), applies response/time limits, refuses redirects and maps a conservative set of seven scalar metrics;
- a Signal Node command (`watch-phonebox`) with sequential configurable polling, a 256-observation in-memory latest-state cache, stale-sample rejection and self-contained NDJSON frames; optional verified HTTPS forwarding is disabled unless configured;
- a 20-second minimum polling interval; polling errors are written to stderr and do not emit a misleading frame;
- a typed fleet-summary contract and a loopback-only PhoneBox publisher client, wired to a one-shot single-host CLI lifecycle (90-second expiry, fixed key and bounded payload);
- a declarative PhoneBox plugin package that reads only the exact `soptraz.signal.fleet` push key, requests no PhoneBox state fields and renders the current pushed fleet summary as text (not a historical chart);
- a strict `signal.node-batch.v1` decoder with a 1 MiB request cap, 256-observation limit, exact device binding, unique observation IDs, five-minute transport freshness window and 30-second clock-skew allowance;
- a bounded in-memory replay-ordering primitive plus a file-backed checkpoint for one Relay process; the file backend recovers after normal restarts but is not a distributed/transactional replay boundary;
- an opt-in shared PostgreSQL runtime with versioned migrations, forced tenant RLS and separate migration, runtime, one-off admin and retention identities;
- transactional PostgreSQL ingest that resolves the tenant from the stored credential, locks/revalidates credential lifecycle, and commits batch ledger, immutable observation history, latest-state projection and replay position before ACK;
- one-off PostgreSQL tenant/team/device provisioning and credential issue/rotate/revoke/list commands; these do not create a human/operator authentication system;
- a bounded device self-history API with inclusive/exclusive RFC3339 time bounds, a 31-day maximum window, up to 500 rows per page, stable keyset cursor and tenant retention enforcement; no team/fleet history endpoint is exposed yet;
- a one-off physical retention purge using a separate least-privilege, non-BYPASSRLS database role; the deployment scheduler must invoke it per tenant and repeat when `morePending` is true;
- a file-backed per-node credential lifecycle primitive: one-time 256-bit base64url tokens, SHA-256 verifiers at rest, rotation, revocation, constant-time hash comparison and a bounded single-process registry;
- a TLS-only Node ingest handler and a verified HTTPS Node sender with bearer authentication, URL/envelope identity binding, session/sequence tracking, bounded transient retries and strict ACK validation;
- an optional private per-Node outbox persists the latest complete snapshot before sending, coalesces newer samples during Relay outages, and clears only after a validated acknowledgement;
- a file-mode single-process Relay state snapshot that persists each device's replay position and bounded latest-observation set together before ACK; PostgreSQL mode uses the shared transactional store described above;
- a concurrent local two-Node TLS integration test for independent credentials, sequence/state isolation, cross-device route rejection and restart recovery;
- a read-only, sorted file-mode Relay fleet-summary projection joined with active credential inventory, including never-seen enrolled devices as unknown and excluding revoked credentials; freshness thresholds, metric value/timestamp preservation and fail-closed handling remain enforced; PostgreSQL team/fleet projection is not yet delivered;
- an opt-in Relay-to-PhoneBox publication loop that sends the latest fleet projection to the Relay host's loopback Agent on startup and at a bounded interval; failed pushes are logged and the next interval retries only the current latest snapshot;
- a privacy-filtered SOPTRAZ `pc-check --json` v1.4.0 importer that emits allow-listed summary observations and requires explicit read-only/inactive-network flags;
- tests covering unsupported versions, redirects, timestamps, privacy boundary and unknown values.

The current SOPTRAZ CLI exposes one-shot diagnostic commands such as `pc-check --json` and specialized reports. Signal imports bounded diagnostic snapshots; it does not run a full diagnostic every few seconds. `publish-fleet` collects a fresh local PhoneBox snapshot and pushes one bounded summary to PhoneBox on loopback; a SOPTRAZ `pc-check` report is optional enrichment, not a prerequisite. PhoneBox-only summaries contain no invented diagnostic finding. When a report is supplied, its entry remains single-source diagnostic context; it does not compare memory values or claim corroboration. Agent versions 0.11.7 and 0.11.8 are source-reviewed but not live-integration-certified. See [PhoneBox widget install guide](docs/PHONEBOX_WIDGET.md).

## Development

Requires Go 1.27.5 (current patched Go toolchain; native macOS ARM64 supported).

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
# Stop relay serve before local file-backed credential list/rotate/revoke commands; restart it afterwards.
```

### PostgreSQL Relay mode

PostgreSQL is opt-in and does not auto-migrate or fall back to file storage. Configure each database identity through a protected service environment or secret manager; never put credentials in source control, shell history or command-line arguments.

```sh
# Apply numbered migrations with the dedicated migration identity.
go run ./cmd/signal relay migrate-postgres

# Run the service with the least-privilege runtime identity.
go run ./cmd/signal relay serve --storage postgres --tls-cert ./tls/server.crt --tls-key ./tls/server.key

# One-off tenant/team/device administration uses SIGNAL_ADMIN_DATABASE_URL.
go run ./cmd/signal relay admin tenant create --slug example --display-name "Example" --retention-days 90

# One-off physical history purge uses SIGNAL_RETENTION_DATABASE_URL.
go run ./cmd/signal relay retention purge --tenant-id <tenant-uuid> --batch-size 1000 --max-batches 100
```

The environment variables are intentionally separate: `SIGNAL_MIGRATOR_DATABASE_URL`, `SIGNAL_DATABASE_URL`, `SIGNAL_ADMIN_DATABASE_URL` and `SIGNAL_RETENTION_DATABASE_URL`. See [PostgreSQL deployment](docs/deploy/postgresql.md) for minimum grants, TLS requirements and operational boundaries. PostgreSQL admin commands do not require stopping the Relay; file-backed credential commands do require the file lock to be released.

The Field exporter from [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151) and the import/streaming adapters from [Signal PR #19](https://github.com/JavierGrecco/SOPTRAZ-Signal/pull/19) are merged into their respective `main` branches. Build from `main` to use the current commands; packaged stable releases are a separate release step. See [the Field telemetry runbook](docs/SOPTRAZ_TELEMETRY.md) for finite imports and [the Node guide](docs/NODE.md) for the live stdin-to-Relay bridge. With `--relay-outbox-file`, the streaming command persists its latest validated snapshot before sending, replaces it with newer snapshots during an outage, and removes it only after a valid ACK. This is latest-state delivery, not time-series history; see [Durable Node outbox](docs/NODE_OUTBOX.md).

Credential enrollment/rotation prints the newly issued bearer token once to standard output. Capture it through a protected file or secret manager; it is not recoverable from the credential file. Without `--relay-outbox-file`, the Node sender retries transient failures briefly and retries on the next successful polling cycle. With that option, the latest snapshot is also kept in a private, bounded local outbox until acknowledged. Do not paste it into tickets, logs or chat. Stop `relay serve` before running credential administration commands because the server holds the credential-store lock; restart it afterwards. The commands are local administration only and do not start a Relay listener.

## Project principles

1. **Source truth stays with the source.** Signal preserves provenance and never silently rewrites a source result.
2. **Unknown is not healthy.** Missing, unsupported, blocked, stale and partial data remain distinct.
3. **Correlation is not causation.** Findings explain what supports them and what remains unproven.
4. **No false independence.** Two adapters reading the same underlying counter do not count as two independent confirmations.
5. **Least privilege.** Per-node credentials, loopback-only PhoneBox access, bounded payloads and no remote command execution.
6. **PhoneBox-first, but independently operable.** PhoneBox is the primary UX and adoption target; Signal owns durable history and works without a PhoneBox panel. SOPTRAZ Field remains an optional enrichment source.

## License

No license has been selected for this repository yet. Until a license is added, do not assume permission to redistribute or reuse its code.
