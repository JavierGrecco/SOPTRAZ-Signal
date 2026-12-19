# ADR 0001: PostgreSQL for the multi-instance Relay

- **Status:** accepted for implementation planning; implementation is not shipped.
- **Date:** 2026-12-19
- **Scope:** SOPTRAZ-Signal Relay only.
- **Related work:** [M2.5 — Multi-team Relay: tenant isolation, RBAC and transactional storage](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/23).

## Context

Signal is the integration, transport and fleet-aggregation service. SOPTRAZ Field remains the local diagnostic/telemetry producer and does not host the Signal Relay database.

The current Relay has two separate local stores:

- `FileCredentialStore` holds per-device credential verifiers and lifecycle metadata.
- `FileRelayStateStore` atomically stores each device's replay position and latest validated observations in one JSON snapshot.

Each file store uses a process-exclusive lock. This is intentionally safe for a single Relay process, but it cannot coordinate independent Relay instances. The in-memory request limiter and fleet projection are also process-local. Running multiple processes against shared files or NFS is not supported.

The current model has a globally unique `deviceId` and no tenant/team identity. Per-device authentication is not equivalent to tenant isolation or operator authorization.

## Decision

Use **PostgreSQL as the shared transactional system of record** for a production/multi-instance Relay. Keep the existing file stores as an explicitly single-process pilot/development mode; do not attempt to make them distributed with shared files, NFS or ad-hoc file locks.

The PostgreSQL implementation will provide two complementary data paths:

- **Current state:** one latest value per metric identity, optimized for fleet views and current dashboards.
- **History:** immutable records for every validated observation in every successfully accepted Node batch, plus an ingest-batch ledger for heartbeat/connectivity reconstruction. Older observations remain in history even when they must not replace a newer latest value.

Historical retention is tenant-configurable and finite by default; it must never become unbounded accidentally. The first implementation stores the observations already present in `signal.node-batch.v1`. It does not claim to retain samples that a Node never sent, and it does not invent discrete device events absent from the wire contract.

The implementation will be introduced behind Relay storage interfaces and an explicit storage-mode configuration. Existing Node wire format `signal.node-batch.v1` remains compatible during the first migration: tenant and team identity are server-owned and are derived from the active credential record, not accepted from the Node payload.

## Data model

Use opaque UUIDs for tenant, team, operator-principal and internal record identifiers. Preserve the existing externally assigned opaque `deviceId` for Node compatibility, but scope it with tenant identity in every database key and query.

Minimum tables:

| Table | Purpose and required constraints |
|---|---|
| `tenants` | Tenant identity, status and lifecycle timestamps. |
| `teams` | Team identity; composite unique key `(tenant_id, team_id)`. |
| `devices` | Device-to-tenant/team assignment and status. Primary key `(tenant_id, device_id)`; foreign key to a team in the same tenant. The initial model permits one primary team per device. |
| `node_credentials` | Credential verifier, generation, issued/revoked timestamps and device binding. Unique token verifier; foreign key to the same tenant/device. Never persist a plaintext bearer token. |
| `node_replay_state` | Current session, sequence, sent timestamp and Relay receive timestamp, keyed by `(tenant_id, device_id)`. |
| `node_ingest_batches` | Append-only ledger of each committed batch: tenant/team/device, session, sequence, protocol version, Node `sent_at`, Relay `received_at` and observation count. Unique `(tenant_id, device_id, session_id, sequence)`; this is also the heartbeat timeline used to derive connectivity history. |
| `node_observation_history` | Append-only record for every observation in an accepted batch. Preserve observation ID, full producer/adapter/measurement/scope identity, scalar JSON value and type, unit, availability, coverage, sample count, optional window/limitations, `observed_at`, `collected_at` and Relay `received_at`. Unique by accepted batch plus observation ID; tenant/device/time and metric-identity indexes support bounded historical queries. Keep a versioned canonical observation JSONB payload for forward compatibility. |
| `node_latest_observations` | One latest observation per metric identity, keyed by tenant, device and the complete producer/adapter/path/metric/scope identity. Store the versioned observation payload as JSONB plus indexed timestamps needed for freshness and merge ordering. This is a projection, not the source of historical truth. |
| `principals` | Human or service identities from the selected OIDC/identity provider; no local password scheme is implied by this ADR. |
| `role_assignments` | Tenant- and team-scoped assignments for `tenant_admin`, `team_admin`, `operator` and `viewer`. |
| `audit_events` | Append-only administrative audit events with actor, tenant, target, action, timestamp and redacted metadata. Never store bearer tokens. |

Tenant-aware foreign keys and unique constraints must prevent a device or credential from referencing a team in another tenant. Device IDs must be unique within a tenant; the initial HTTP route can continue to use `deviceId` because the authenticated credential lookup returns exactly one tenant/device binding. If a future API requires globally-addressable device routes, the route version must be designed explicitly rather than trusting a tenant ID from the client.

## Ingest transaction and concurrency

Authentication must still occur before the HTTP handler reads the request body. The credential verifier returns a trusted internal principal containing at least tenant ID, team ID, device ID and credential generation. These fields never come from the Node JSON body.

The acceptor then revalidates the credential generation and active status **inside the same database transaction** as the state update. This closes the race where a credential is rotated or revoked after the initial pre-body authentication but before persistence.

For each valid batch:

1. Begin a database transaction.
2. Lock the active credential/device row for the authenticated tenant/device. This serializes concurrent batches and credential rotation/revocation for one device while allowing different devices to progress concurrently.
3. Verify the credential generation is still active and the authenticated tenant/team/device binding has not changed.
4. Lock and read that device's replay position. Apply the existing replay contract: the first batch in a session starts at sequence 1; sequence must strictly advance within a session; a new session starts at sequence 1; `sentAt` must strictly advance.
5. Merge each metric by the existing identity tuple. Replace a stored value only when the incoming `ObservedAt` is later, or when equal and `CollectedAt` is later. Preserve source timestamps.
6. Insert the ingest-batch ledger row and one immutable history row for every observation in the accepted batch. This includes valid older/out-of-order observations and explicit unavailable/unknown/null samples; they are useful evidence and must not be silently discarded merely because they do not win the latest-state merge.
7. Update the new replay position and Relay `last_seen`, and upsert the latest observations using the timestamp ordering rule above.
8. Commit.
9. Only after commit succeeds, return the existing positive Node acknowledgement.

Replay position, ingest ledger, observation history, last-seen and latest observations must commit or roll back together. A duplicate/replayed batch must create no second history record. A database error, serialization failure or failed commit must never produce an ACK. The HTTP layer maps replay conflicts, validation failures and temporary database unavailability to explicit existing/new error classes.

Use normal PostgreSQL transactions with row-level locks and constraints first; avoid a global advisory lock. Use retryable transaction handling only for explicitly retryable SQLSTATEs and with a small bounded retry budget. Never retry an ingest after a commit whose outcome is unknown without an idempotency/replay check.

The credential row lock is the serialization point for a single device. This is deliberately conservative and easy to reason about; different devices remain concurrent. A future optimization must preserve the same linearizable per-device replay ordering.

## Tenant isolation and authorization

- Derive tenant and team from the verified credential/device record on the server. Ignore or reject client-supplied tenant/team claims in Node payloads.
- Every fleet, device, credential, enrollment, rotation, revocation, export and PhoneBox projection query must be scoped by an authenticated tenant and, where applicable, team.
- Use application-layer authorization and tenant-scoped repository methods as the primary policy.
- Add PostgreSQL Row-Level Security (RLS) as defense in depth for tenant-owned tables. Set tenant context transaction-locally (for example, `SET LOCAL`) on every tenant-scoped transaction; do not use a connection-global setting that can leak across pooled requests.
- The application database role must not own tenant tables, be a superuser or have `BYPASSRLS`. Migrations run under a separate privileged role.
- Return non-enumerating authorization failures for cross-tenant resources: callers must not learn whether another tenant's device, credential or metric exists.
- PhoneBox is an output adapter, not an authorization boundary. Build its fleet projection from a tenant-scoped query; never publish a mixed-tenant fleet to a tenant-specific destination.

Human/service identity and OIDC integration must be selected and threat-modeled before exposing remote administrative endpoints. Node credentials remain machine identities and must not be reused as operator credentials.

## Storage interfaces and rollout

Introduce context-aware storage interfaces for:

- pre-body Node credential authentication;
- transactional batch acceptance;
- tenant-scoped fleet and inventory reads;
- credential enrollment, rotation, revocation and listing;
- transaction-safe administrative/audit writes.

The existing file stores may be adapted behind the same higher-level application interfaces only where their single-process semantics are honest. They must not pretend to provide tenant isolation, shared transactions or multi-instance safety.

Provide explicit modes:

- `file`: existing single-process pilot mode, preserving today's CLI behavior.
- `postgres`: shared transactional mode; requires a database URL/secret and an initialized schema. It must fail closed if the database is unavailable or the schema version is incompatible.

Do not silently fall back from PostgreSQL to files. Do not allow two modes to write to the same live state. Expose the selected mode clearly at startup without printing credentials or connection secrets.

## Migration from the pilot stores

Migration is an offline, reviewed operation:

1. Stop the file-backed Relay and verify both exclusive locks are released.
2. Take protected copies of the credential and combined state files and record their hashes.
3. Require an explicit bootstrap tenant and team mapping. Do not infer organization ownership from a `deviceId`, hostname or telemetry field.
4. Validate that every state device has a matching active or revoked credential record; fail on orphans, duplicates, invalid verifiers or inconsistent timestamps.
5. Preview counts and target tenant/team assignments without exposing credential verifiers or telemetry payloads.
6. Import credentials, replay positions and latest observations in a single database transaction or resumable migration transaction with a deterministic migration ID.
7. Verify counts, replay positions, metric identities and observation hashes before cutover.
8. Start exactly one PostgreSQL-backed Relay, perform a controlled Node ingest, then add further instances behind the same TLS/load-balancing endpoint.
9. Retain protected source backups for a defined rollback period. Rollback means stopping PostgreSQL writers and restoring the file snapshot; never run both writers concurrently.

A migration must not split one legacy device across tenants. If the required mapping is ambiguous, stop and require operator correction.

## Operations and security requirements

- Require TLS to PostgreSQL for remote database connections and verify the server identity.
- Store the database credential in an OS secret manager or protected service environment, not in a checked-in config or logs.
- Use a dedicated least-privilege application role and a separate migration role.
- Bound the connection pool, request concurrency, transaction duration and statement timeout.
- Monitor database availability, pool saturation, transaction retries, ingest latency, rejected replay, per-tenant device counts and ingest rate. Logs must redact Authorization headers, bearer tokens, DSNs and credential verifiers.
- Define tenant quotas and finite history retention before broad onboarding. PostgreSQL mode records each accepted observation by default; retention is configurable per tenant, enforced by a scheduled bounded deletion/partition-retirement job, auditable when changed, and observable through per-tenant storage metrics. Never silently disable history or retain it forever because a policy is missing.
- Historical queries must always require tenant scope, device/metric identity and a bounded time range; use stable cursor pagination, explicit maximum window/row limits, and indexes aligned with the filter/order. Do not expose arbitrary SQL or unbounded exports.
- Keep source timestamps distinct: `observed_at` (measurement time), `collected_at` (producer collection time), `sent_at` (batch time), and `received_at` (Relay time). Late-arriving records remain in history while the latest projection follows the timestamp merge rule.
- Derive online/stale/offline intervals from the ingest-batch receive-time ledger and the configured freshness thresholds. These intervals are estimates under that policy, not proof of the exact physical disconnect time. Discrete alerts, boot/shutdown reasons and configuration-change events require a versioned Node event contract; do not infer them from metric snapshots.
- Document encrypted backups, point-in-time recovery, restore drills, migration rollback and key/credential rotation.
- Keep file mode restricted to controlled single-tenant pilots until this ADR's implementation and acceptance tests are complete.

## Required tests and release gates

- PostgreSQL integration tests with two tenants and at least two teams per tenant.
- Negative authorization tests for cross-tenant and cross-team reads, ingest, export, PhoneBox publication and credential lifecycle operations.
- Concurrent same-device sends through two independent Relay instances sharing one PostgreSQL database; prove no sequence regression, duplicate ACK or lost latest observation.
- Concurrent different-device sends; prove they are not serialized behind one global lock.
- Credential rotate/revoke racing with authenticated in-flight ingest; an old generation must not commit after revocation wins the credential lock.
- Process termination before commit, during transaction, after commit and before ACK; recovery must preserve the committed replay/latest state and reject replays.
- Migration tests from representative file-store fixtures, including orphan and ambiguous mapping rejection. Because file mode only kept the latest snapshot, migration may seed at most one explicitly marked legacy-history point per stored metric; it must not fabricate older measurements.
- History tests proving one row per accepted observation, no rows for rejected/replayed batches, same-batch atomic rollback on failure, and tenant isolation for historical reads/exports.
- Out-of-order observation tests proving that old values are queryable in history but cannot roll the latest projection backwards; test retention boundaries and cursor pagination.
- Connectivity-history tests deriving threshold-based online/stale/offline intervals from batch receive times, including gaps, restarted sessions and clock skew.
- RLS tests using the actual least-privilege application role, not a superuser/table owner.
- Backup/restore and schema-upgrade tests.
- Independent security review and physical multi-Node deployment certification on separate hosts and real network paths before production claims.

## Consequences

**Benefits:** deterministic shared state, safe concurrent Relay instances, a clear server-side tenant trust boundary, an auditable ingest ledger, retained measurement history and a path to historical fleet analysis and controlled horizontal scaling.

**Costs:** PostgreSQL becomes an operational dependency; migrations, pooling, backup/restore, RLS policy, retention jobs, historical query limits and schema compatibility become release responsibilities. The current file stores remain useful only for local/pilot mode and cannot recreate history they never stored.

**Not included in this ADR:** remote shell/commands, remote diagnostics, automatic repair, discrete Node event ingestion before a versioned event contract, or a public administrative API before identity/RBAC threat modeling is complete.
