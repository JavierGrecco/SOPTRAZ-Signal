# Architecture

## 1. Responsibility boundaries

Signal is the persistent history and fleet-context companion for PhoneBox first, not a replacement monitor or diagnostic engine.

- **PhoneBox** owns live PC readers, panel state, widgets, notifications, controls and automation.
- **Signal** owns durable observation history, source provenance, retention, authenticated transport, bounded history queries and the local history-to-widget bridge.
- **SOPTRAZ Field** owns deeper technical diagnostics and is an optional enrichment source, not a dependency of the core PhoneBox history workflow.

PhoneBox is the primary user-facing surface but remains optional at runtime: it works with Signal disabled, and Signal history/API remains useful without a PhoneBox panel. Neither repository is forked or vendored.

## 2. Deployment units

### Signal Node

One node runs on each computer whose observations are to be reported. It has narrowly scoped source adapters:

1. **PhoneBox local-state adapter (primary first-party input):** reads the local Agent over loopback. It extracts only the allow-listed `pc` fields from `GET /api/state`; it does not retain the full response. The companion must run under the Agent's OS account on Windows/Linux PhoneBox 0.11.8+.
2. **SOPTRAZ adapter (optional enrichment):** imports an explicitly supplied `pc-check --json` diagnostic report or a versioned `soptraz.telemetry.v1` snapshot/NDJSON stream. The telemetry adapter validates the public contract without importing SOPTRAZ Go packages; device ID, platform and architecture are supplied explicitly because Field intentionally omits host identity. `signal import-soptraz-telemetry` handles a finite snapshot or bounded NDJSON file/stdin import and, when explicitly enabled, forwards only the latest complete snapshot to Relay. `signal watch-soptraz-telemetry` consumes a live NDJSON stream from stdin, validates and emits each complete snapshot locally, and forwards every fresh snapshot as its own Relay batch using one per-process session and monotonically increasing sequence. Both modes use the Node per-device credential and verified HTTPS; neither sends anything without explicit Relay flags. The streaming mode has bounded per-record memory and a maximum one-request-per-second send rate. Signal PR #20 adds an optional per-Node latest-snapshot outbox on `main`; without that flag, a network failure stops delivery and no durable offline queue exists. The outbox coalesces newer snapshots and is not historical storage. Neither mode executes Field or repeatedly runs a diagnostic.
3. **Other adapters:** future sources must declare the same provenance, coverage, scope and privacy metadata.

A node converts each usable scalar into a versioned Observation. The `watch-phonebox` command polls PhoneBox, validates each batch, keeps the latest observations in a bounded in-memory store and writes a self-contained JSON-array frame to stdout. The one-shot `publish-fleet` path builds a bounded PhoneBox-only single-host fleet summary and posts it to the local Agent; an explicitly supplied SOPTRAZ report can be added as optional diagnostic context. This metadata match is not proof of physical identity; the report remains one-shot diagnostic context and is not treated as independent corroboration.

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
- currently offers an opt-in legacy loopback summary publisher on the Relay host; for remote multi-host history, the target design is a per-host companion which pulls authorized history and pushes to its co-located Agent.

PostgreSQL history and finite tenant retention are now implemented as an opt-in path, with a bounded device self-history API and one-off physical purge. SOPTRAZ remains the owner of diagnostic reports and intervention evidence. The current implementation is not yet a production multi-tenant fleet service: human/operator authentication, team/fleet authorization and history, multi-Relay concurrency, backup/restore, file-store migration and independent security review remain open gates.

## 3. Data flow

```mermaid
flowchart LR
  subgraph Host["Each PhoneBox host"]
    PB["PhoneBox Agent"]
    C["Signal local companion"]
    W["Declarative Signal widget"]
    PB -->|"loopback: pc allow-list"| C
    C -->|"loopback: bounded push value"| PB
    PB --> W
  end
  C -->|"verified TLS + per-device credential"| R["Signal Relay"]
  R --> DB["PostgreSQL history"]
  DB -->|"scoped read-only history query"| C
  F["Optional SOPTRAZ Field"] -->|"versioned diagnostic enrichment"| R
```

The diagram is the **target PhoneBox-first topology**, not a claim that the long-running companion or historical widget already ships. Today, Signal provides the local PhoneBox reader, Node forwarding, transactional PostgreSQL ingest and device self-history; it does not yet provide the per-host resident companion, separate read-only history credential or historical push projection. The code allow-list admits 0.11.7 and 0.11.8 after source review, but neither is live-certified. PhoneBox 0.11.8's Windows/Linux local-peer rule requires the collector/publisher to share the Agent's OS account; macOS behaviour is unchanged.

## 4. Runtime separation

- Node polling and transport are independent from the PhoneBox panel's refresh cycle.
- The local PhoneBox source is polled through loopback only. Signal does not use the PhoneBox phone key, webhook key or config file.
- PhoneBox 0.11.8 on Windows/Linux refuses loopback callers from a different OS account. The future companion must therefore run as the same OS user as the Agent; do not route around LocalPeer or expose the settings port.
- The Relay's legacy optional PhoneBox output remains loopback-only and refreshes the fixed `soptraz.signal.fleet` key with a 90-second TTL. It is opt-in with `--phonebox-publish`; on Agent 0.11.8 Windows/Linux the Relay process must share the Agent's OS account. This current latest-summary publisher is not the planned per-host historical bridge.
- The declarative PhoneBox widget has no network, process execution or secret access. It renders only a declared pushed key.
- Other presentation targets can be added without changing source collectors or the observation contract.

## 5. Initial operational limits

- The PhoneBox Node defaults to a 30-second interval, enforces a 20-second minimum and polls sequentially. The minimum avoids keeping PhoneBox's 15-second GPU-demand window continuously active.
- Do not run `pc-check`, event-log collection or disk diagnostics every 10 seconds. These remain explicit snapshots or slower, policy-controlled jobs.
- The current Node cache holds at most 256 latest observations in process memory and is lost on restart. When `--relay-outbox-file` is explicitly enabled, a separate private local outbox persists only the latest complete snapshot awaiting a Relay ACK; it coalesces newer snapshots and is not a telemetry history. File-backed Relay mode stores replay position and latest observations in one single-process snapshot. PostgreSQL mode stores tenant-scoped batches, observation history, replay position and latest-state projections transactionally in shared storage. The current in-process fleet projection/publisher joins the file-backed snapshot with the local credential registry: active enrolled devices that have never sent appear as `unknown`; revoked credentials are excluded. Online/stale/offline derives from Relay receive time, not metric timestamps. PostgreSQL team/fleet views and PhoneBox historical publication remain future work.
- Mark a node stale/offline based on last-seen time; never replace missing readings with zero.
- Alert rules must be debounced and trend-aware. An isolated spike is not a diagnosis.
