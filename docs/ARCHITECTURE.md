# Architecture

## 1. Responsibility boundaries

Signal is an integration and evidence-correlation layer, not a replacement diagnostic engine.

- **SOPTRAZ Field** owns local technical diagnostics, source-specific interpretation, evidence and intervention records.
- **PhoneBox** owns its own readers, panel state, widgets and notifications.
- **Signal** owns adapters, transport, provenance normalization, correlation, fleet aggregation and output adapters.

SOPTRAZ Field must remain fully operational without Signal. Signal must remain operational without PhoneBox. PhoneBox is integrated as an optional source and presentation target, not vendored or forked.

## 2. Deployment units

### Signal Node

One node runs on each computer whose observations are to be reported. It has narrowly scoped source adapters:

1. **PhoneBox local-state adapter (optional):** reads the local agent over loopback. It extracts only the allow-listed `pc` fields from `GET /api/state`; it does not retain the full response.
2. **SOPTRAZ adapter:** imports an explicitly supplied `pc-check --json` diagnostic report or a versioned `soptraz.telemetry.v1` snapshot/NDJSON stream. The telemetry adapter validates the public contract without importing SOPTRAZ Go packages; device ID, platform and architecture are supplied explicitly because Field intentionally omits host identity. `signal import-soptraz-telemetry` handles a finite snapshot or bounded NDJSON file/stdin import and, when explicitly enabled, forwards only the latest complete snapshot to Relay. `signal watch-soptraz-telemetry` consumes a live NDJSON stream from stdin, validates and emits each complete snapshot locally, and forwards every fresh snapshot as its own Relay batch using one per-process session and monotonically increasing sequence. Both modes use the Node per-device credential and verified HTTPS; neither sends anything without explicit Relay flags. The streaming mode has bounded per-record memory and a maximum one-request-per-second send rate. Signal PR #20 adds an optional per-Node latest-snapshot outbox on `main`; without that flag, a network failure stops delivery and no durable offline queue exists. The outbox coalesces newer snapshots and is not historical storage. Neither mode executes Field or repeatedly runs a diagnostic.
3. **Other adapters:** future sources must declare the same provenance, coverage, scope and privacy metadata.

A node converts each usable scalar into a versioned Observation. The `watch-phonebox` command polls PhoneBox, validates each batch, keeps the latest observations in a bounded in-memory store and writes a self-contained JSON-array frame to stdout. The one-shot `publish-fleet` path additionally imports a report explicitly supplied by the operator, validates device ID/platform/architecture metadata, builds a bounded single-host fleet summary and posts it to the local PhoneBox Agent. This metadata match is not proof of physical identity; the report remains one-shot diagnostic context and is not treated as independent corroboration.

The Relay transport envelope remains `signal.node-batch.v1` with strict size limits, device identity binding, freshness validation and replay protection. File-backed mode persists replay position and latest observations in one locked local snapshot and is restricted to a single process. PostgreSQL mode is an explicit opt-in shared backend: credential verification, tenant/device authorization, batch ledger, immutable observation history, latest-state projection and replay position are handled transactionally before ACK, with tenant RLS and separate runtime, migration, administration and retention identities. PostgreSQL mode also provides bounded device self-history and a one-off retention purge. The Node sender, TLS ingress and durable latest-snapshot outbox are on `main`; live multi-machine and two-Relay concurrency certification remain pending. The existing local fleet projection/publisher is still file-backed; PostgreSQL-backed team/fleet projection is not yet delivered. See [Relay Node batch protocol](RELAY_PROTOCOL.md) and [PostgreSQL deployment](deploy/postgresql.md).

A Node does not accept remote commands.

### Signal Relay

The Relay is the trust boundary for multi-machine aggregation:

- authenticates a unique credential for each node;
- binds credentials to opaque device IDs and an allow-listed set of capabilities;
- validates schema, timestamps, sequence and payload sizes;
- rejects replayed or stale sessions;
- keeps the latest accepted state per device in the first release;
- produces an allow-listed fleet summary;
- optionally forwards that summary to a PhoneBox agent on the same host.

PostgreSQL history and finite tenant retention are now implemented as an opt-in path, with a bounded device self-history API and one-off physical purge. SOPTRAZ remains the owner of diagnostic reports and intervention evidence. The current implementation is not yet a production multi-tenant fleet service: human/operator authentication, team/fleet authorization and history, multi-Relay concurrency, backup/restore, file-store migration and independent security review remain open gates.

## 3. Data flow

```mermaid
flowchart LR
  subgraph Host["Each managed computer"]
    S["SOPTRAZ Field reports"]
    P["PhoneBox local agent /api/state"]
    N["Signal Node"]
    S --> N
    P -->|"loopback; pc allow-list"| N
  end
  N -->|"optional: verified TLS + per-node credential"| R["Signal Relay"]
  R --> F["Validated fleet state"]
  F -->|"loopback POST /api/push"| PB["PhoneBox on relay host"]
  PB --> W["Declarative Signal widget"]
```

The diagram shows the logical integration topology, not a certification of a live production deployment. Today, the Node can run locally, emit NDJSON frames, execute a one-shot local PhoneBox publish, or forward observations to the opt-in TLS Relay. PostgreSQL mode provides shared transactional ingest and device self-history, but no two-Relay or physical multi-node deployment has been certified. PhoneBox remains an optional presentation target.

## 4. Runtime separation

- Node polling and transport are independent from the PhoneBox panel's refresh cycle.
- A local PhoneBox source is polled through loopback only. Signal does not use the PhoneBox phone key, webhook key or config file.
- The Relay's optional PhoneBox output is also loopback-only and refreshes the fixed `soptraz.signal.fleet` push key with a 90-second TTL. It is opt-in with `--phonebox-publish`, runs at a bounded 10-second-to-1-minute interval (30 seconds by default), and never uses a PhoneBox webhook key. A failed push logs an error; the next interval retries the current state, not a historical queue.
- The declarative PhoneBox widget has no network, process execution or secret access. It renders only a declared pushed key.
- Other presentation targets can be added without changing source collectors or the observation contract.

## 5. Initial operational limits

- The PhoneBox Node defaults to a 30-second interval, enforces a 20-second minimum and polls sequentially. The minimum avoids keeping PhoneBox's 15-second GPU-demand window continuously active.
- Do not run `pc-check`, event-log collection or disk diagnostics every 10 seconds. These remain explicit snapshots or slower, policy-controlled jobs.
- The current Node cache holds at most 256 latest observations in process memory and is lost on restart. When `--relay-outbox-file` is explicitly enabled, a separate private local outbox persists only the latest complete snapshot awaiting a Relay ACK; it coalesces newer snapshots and is not a telemetry history. File-backed Relay mode stores replay position and latest observations in one single-process snapshot. PostgreSQL mode stores tenant-scoped batches, observation history, replay position and latest-state projections transactionally in shared storage. The current in-process fleet projection/publisher joins the file-backed snapshot with the local credential registry: active enrolled devices that have never sent appear as `unknown`; revoked credentials are excluded. Online/stale/offline derives from Relay receive time, not metric timestamps. PostgreSQL team/fleet views and PhoneBox historical publication remain future work.
- Mark a node stale/offline based on last-seen time; never replace missing readings with zero.
- Alert rules must be debounced and trend-aware. An isolated spike is not a diagnosis.
