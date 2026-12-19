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
2. **SOPTRAZ adapter:** imports an explicitly supplied `pc-check --json` diagnostic report or a versioned `soptraz.telemetry.v1` snapshot/NDJSON stream. The telemetry adapter validates the public contract without importing SOPTRAZ Go packages; device ID, platform and architecture are supplied explicitly because Field intentionally omits host identity. `signal import-soptraz-telemetry` handles a finite snapshot or bounded NDJSON file/stdin import and, when explicitly enabled, forwards only the latest complete snapshot to Relay. `signal watch-soptraz-telemetry` consumes a live NDJSON stream from stdin, validates and emits each complete snapshot locally, and forwards every fresh snapshot as its own Relay batch using one per-process session and monotonically increasing sequence. Both modes use the Node per-device credential and verified HTTPS; neither sends anything without explicit Relay flags. The streaming mode has bounded per-record memory and a maximum one-request-per-second send rate. Draft Signal PR #20 adds an optional per-Node latest-snapshot outbox; without that flag, a network failure stops delivery and no offline queue exists. The outbox coalesces newer snapshots and is not historical storage. Neither mode executes Field or repeatedly runs a diagnostic.
3. **Other adapters:** future sources must declare the same provenance, coverage, scope and privacy metadata.

A node converts each usable scalar into a versioned Observation. The `watch-phonebox` command polls PhoneBox, validates each batch, keeps the latest observations in a bounded in-memory store and writes a self-contained JSON-array frame to stdout. The one-shot `publish-fleet` path additionally imports a report explicitly supplied by the operator, validates device ID/platform/architecture metadata, builds a bounded single-host fleet summary and posts it to the local PhoneBox Agent. This metadata match is not proof of physical identity; the report remains one-shot diagnostic context and is not treated as independent corroboration.

The Relay transport envelope is defined as `signal.node-batch.v1` and has a strict size-bounded decoder, device identity binding, freshness validation, per-node credential primitives and local authorization checks. The file-backed combined state store persists replay position and the latest observation set in one snapshot, with one lock and one write/replace operation; this prevents a successfully accepted sequence from being persisted separately from the telemetry it acknowledges. This remains a single-process file store, not a transactional multi-instance database. The opt-in verified-HTTPS Node sender and TLS ingress are implemented on `main`, but live multi-machine certification is still pending. The Relay derives a sorted in-process fleet summary by joining its latest-state snapshot with the active local credential registry. Enrolled devices that have not sent a batch appear as `unknown` with null `LastSeen` and no metrics; revoked credentials are excluded. An optional periodic publisher sends that projection to a PhoneBox Agent on the Relay host through the loopback-only client; it is disabled by default and is not a remote status endpoint. See [Relay Node batch protocol](RELAY_PROTOCOL.md).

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

The first release does not need a long-term telemetry database. SOPTRAZ remains the owner of diagnostic reports and intervention evidence. Historical retention should be added only with an explicit privacy and storage design. **The initial TLS ingest service is implemented on `main`, but is not yet a production Relay release.**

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

The diagram shows the target fleet topology, not the current release state. Today, the Node can run locally and emit NDJSON frames or execute a one-shot local PhoneBox publish using an explicit SOPTRAZ report. The Node batch protocol, TLS ingress and opt-in HTTPS sender are implemented, but no live multi-node deployment has been certified yet. A single-machine installation can run these commands alongside PhoneBox. A fleet deployment is a future one-Node-per-computer design with one Relay on a central host. The central PhoneBox installation remains optional.

## 4. Runtime separation

- Node polling and transport are independent from the PhoneBox panel's refresh cycle.
- A local PhoneBox source is polled through loopback only. Signal does not use the PhoneBox phone key, webhook key or config file.
- The Relay's optional PhoneBox output is also loopback-only and refreshes the fixed `soptraz.signal.fleet` push key with a 90-second TTL. It is opt-in with `--phonebox-publish`, runs at a bounded 10-second-to-1-minute interval (30 seconds by default), and never uses a PhoneBox webhook key. A failed push logs an error; the next interval retries the current state, not a historical queue.
- The declarative PhoneBox widget has no network, process execution or secret access. It renders only a declared pushed key.
- Other presentation targets can be added without changing source collectors or the observation contract.

## 5. Initial operational limits

- The PhoneBox Node defaults to a 30-second interval, enforces a 20-second minimum and polls sequentially. The minimum avoids keeping PhoneBox's 15-second GPU-demand window continuously active.
- Do not run `pc-check`, event-log collection or disk diagnostics every 10 seconds. These remain explicit snapshots or slower, policy-controlled jobs.
- The current Node cache holds at most 256 latest observations in process memory and is lost on restart. When `--relay-outbox-file` is explicitly enabled, a separate private local outbox persists only the latest complete snapshot awaiting a Relay ACK; it coalesces newer snapshots and is not a telemetry history. A new file-backed Relay snapshot stores each device's last accepted session/sequence/send time, Relay receive time (`LastSeen`) and latest observations together; this is single-process local durability only. A read-only projection joins this snapshot with the credential registry: every active enrolled device appears, including never-seen devices as `unknown` with null `LastSeen` and empty metrics. Revoked credentials are excluded. Online (through 90s), stale (over 90s through 5m) and offline (over 5m) derive only from Relay receive time. Metric values, availability and `observedAt` are preserved; status transitions are not persisted. The summary can be published locally to PhoneBox when explicitly enabled and is not served through a remote status API.
- Mark a node stale/offline based on last-seen time; never replace missing readings with zero.
- Alert rules must be debounced and trend-aware. An isolated spike is not a diagnosis.
