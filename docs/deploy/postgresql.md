# PostgreSQL Relay: runtime, history and retention

This guide covers PostgreSQL schema management, transactional Node ingest, device-scoped history reads, and physical history retention in SOPTRAZ-Signal. PostgreSQL remains an opt-in shared runtime. Tenant/team/device provisioning and credential lifecycle are one-off CLI operations; the self-history API is bounded to the credential-owning device; and physical retention is run through a separate one-off maintenance identity. This is an implementation and operations guide, not a production-readiness certification. File-backed mode remains a single-process pilot.

## Supported database connection

The migration command reads SIGNAL_MIGRATOR_DATABASE_URL from the migration environment. The running PostgreSQL Relay reads SIGNAL_DATABASE_URL from its runtime service environment. Keeping these DSNs separate lets the migration identity own schema changes while the Relay uses a least-privilege runtime role. Neither command accepts a DSN argument, because command-line arguments can be visible in process listings.

For a local development database, set this protected environment variable before running:

    export SIGNAL_MIGRATOR_DATABASE_URL=postgres://signal_migrator:REDACTED@localhost:5432/signal?sslmode=disable
    signal relay migrate-postgres

    export SIGNAL_DATABASE_URL=postgres://signal_runtime:REDACTED@localhost:5432/signal?sslmode=disable
    signal relay serve --storage postgres --tls-cert /etc/signal/relay.crt --tls-key /etc/signal/relay.key

For a remote database, the URL must use sslmode=verify-full; make the database CA available through the normal PostgreSQL/pgx certificate configuration. Both database URLs must use sslmode=verify-full when remote; the Relay refuses remote disable, allow, prefer, or require TLS modes. Local loopback development may use sslmode=disable.

Do not put the DSN or password in source control, shell history, service arguments, issue comments or logs. Supply it using a protected service environment/secret manager. Rotate the migration credential after one-off schema bootstrap where operational policy requires it.

## Migration behavior

signal relay migrate-postgres:

1. opens a bounded connection pool and verifies connectivity;
2. acquires a PostgreSQL advisory transaction lock so concurrent startup invocations serialize;
3. creates/reads the signal.schema_migrations ledger;
4. applies every pending numbered migration in order in one transaction;
5. records each applied version in that same transaction.

Migration 0001 creates the tenant/device/credential/replay/history schema. Migration 0002 adds the credential-hash-only lookup policy required to identify a tenant from a Node bearer token without trusting tenant data in the request. Migration 0003 adds a restrictive SELECT policy that requires both the trusted tenant and device context before a runtime Node can read observation history. Do not edit released migration files; ship later changes as a new numbered migration.

A failed statement rolls back the schema changes and version record together. The command is safe to run again after a successful migration. A database schema newer than the binary fails closed.

Run migrations with a dedicated database owner/migration identity using SIGNAL_MIGRATOR_DATABASE_URL. The production Relay role used by SIGNAL_DATABASE_URL must be a separate non-owner role without SUPERUSER or BYPASSRLS. Do not run the application as the migration/schema-owner role.

### Runtime database grants

Create the runtime identity separately after applying migrations. The following is the minimum table access required by transactional ingest and device self-history reads; it does not grant administrative provisioning, physical retention or schema changes:

```sql
CREATE ROLE signal_runtime LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOBYPASSRLS;
GRANT CONNECT ON DATABASE signal TO signal_runtime;
GRANT USAGE ON SCHEMA signal TO signal_runtime;

GRANT SELECT ON signal.schema_migrations,
                signal.node_credentials,
                signal.devices,
                signal.teams,
                signal.tenant_data_policies,
                signal.node_replay_state,
                signal.node_ingest_batches,
                signal.node_latest_observations,
                signal.node_observation_history
TO signal_runtime;

GRANT INSERT ON signal.node_ingest_batches,
                signal.node_observation_history
TO signal_runtime;

GRANT INSERT, UPDATE ON signal.node_replay_state,
                        signal.node_latest_observations
TO signal_runtime;
```

Set the runtime login password through a protected secret-management process (for example, an interactive `psql \\password signal_runtime` prompt). Do not place a plaintext password in a checked-in SQL file or shell history.

The role intentionally has no UPDATE permission on `node_credentials`, no DELETE permission on telemetry tables, and no CREATE/ALTER/DDL permission. PostgreSQL RLS remains mandatory even when these grants are installed. The history SELECT grant is paired with migration 0003's restrictive device-scoped policy; the query layer also binds the device from the credential and always filters by it. Review and narrow grants again as new read surfaces are added. Do not reuse this runtime role as the migration identity.

### One-off administration identity

The `signal relay admin` commands use a separate `SIGNAL_ADMIN_DATABASE_URL`. This identity is deliberately more privileged than the runtime role, because the CLI creates tenants and teams before a tenant context exists. It has `BYPASSRLS`, but is not a superuser, has no DDL or role-management privileges, and receives grants only on the administration tables. It must never be configured on the long-running Relay service.

```sql
CREATE ROLE signal_admin LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT BYPASSRLS;
GRANT CONNECT ON DATABASE signal TO signal_admin;
GRANT USAGE ON SCHEMA signal TO signal_admin;

GRANT SELECT ON signal.schema_migrations TO signal_admin;
GRANT SELECT, INSERT ON signal.tenants,
                        signal.teams,
                        signal.tenant_data_policies,
                        signal.devices
TO signal_admin;
GRANT SELECT, INSERT, UPDATE ON signal.node_credentials TO signal_admin;
GRANT INSERT ON signal.audit_events TO signal_admin;
```

Set its login secret through a protected secret-management process (for example, an interactive `psql \\password signal_admin` prompt). Do not store a plaintext password in SQL files or shell history. This role can administer tenant identity and device credentials, but it has no grants on observation history, ingest batches, replay state or latest telemetry. Treat its DSN as an offline operator credential, use it only for one-off commands, and keep its output in a protected terminal because device enrollment/rotation prints a bearer token once.

Example bootstrap sequence:

```sh
export SIGNAL_ADMIN_DATABASE_URL='postgres://signal_admin:REDACTED@localhost:5432/signal?sslmode=disable'

signal relay admin tenant create --slug example-org --display-name "Example Organization" --retention-days 90
signal relay admin team create --tenant-id <tenant-uuid> --slug operations --display-name "Operations"
signal relay admin device enroll --tenant-id <tenant-uuid> --team-id <team-uuid> --device-id workstation-01 --platform windows --architecture amd64
```

The enrollment response prints the bearer credential once; place it in the Node's protected token file/secret manager. Do not paste it into issues, chat, shell history or logs. To replace or invalidate a device token, use `signal relay admin credential rotate` or `revoke`. Use `list` to inspect generation and revocation metadata; it never returns token material. The old file-store `signal relay credential` commands remain separate and are not used by PostgreSQL mode.

### Retention maintenance identity

Physical retention uses a third, separate `SIGNAL_RETENTION_DATABASE_URL`. Unlike the one-off admin identity, the retention role does **not** have `BYPASSRLS`; it sets a tenant scope, enumerates that tenant's devices, then binds `signal.device_id` for each bounded purge transaction. The restrictive history SELECT policy remains active.

```sql
CREATE ROLE signal_retention LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOBYPASSRLS;
GRANT CONNECT ON DATABASE signal TO signal_retention;
GRANT USAGE ON SCHEMA signal TO signal_retention;

GRANT SELECT ON signal.schema_migrations TO signal_retention;
GRANT SELECT ON signal.tenant_data_policies,
                signal.devices,
                signal.node_observation_history,
                signal.node_ingest_batches
TO signal_retention;
GRANT DELETE ON signal.node_observation_history,
                signal.node_ingest_batches
TO signal_retention;
GRANT INSERT ON signal.audit_events TO signal_retention;
```

The role cannot read or alter credentials, latest state, replay position or administrative identities. It cannot change retention policies or execute DDL. Store its password in a protected scheduler secret, not a checked-in file.

Run a bounded purge for each tenant from a scheduled maintenance job:

```sh
export SIGNAL_RETENTION_DATABASE_URL='postgres://signal_retention:REDACTED@localhost:5432/signal?sslmode=disable'
signal relay retention purge --tenant-id <tenant-uuid> --batch-size 1000 --max-batches 100
```

Each transaction deletes at most `batch-size` expired observations for one device, removes an ingest-batch ledger row only after its final historical observation is gone, and records an audit event. A run is bounded to `batch-size × max-batches` observations; `morePending: true` means the scheduler should invoke another run. Latest observations and replay state are never deleted. Retention is calculated from `observed_at`, so late-arriving old samples are eligible for purge immediately.

## Tenant isolation contract

Tenant-owned tables enable and force PostgreSQL Row-Level Security. Each tenant transaction must set its own tenant identity inside that transaction before accessing data:

    SELECT set_config('signal.tenant_id', '<trusted-server-side-tenant-uuid>', true);

The third argument true makes the setting transaction-local. Never set a connection-global tenant variable on a pooled connection. The tenant UUID must come from the server-side authenticated principal or credential/device record; it must never be accepted from a Node batch body or an untrusted request parameter.

Tenant and team status are enforced as part of the runtime trust boundary. Only an `active` tenant and `active` team/device can ingest Node batches or read device self-history; `suspended` and `closed` tenants fail closed. The one-off admin CLI also refuses to create a team in an inactive tenant or enroll a device in an inactive tenant/team. Credential rotation and revocation remain available while a tenant is suspended so operators can perform recovery and incident-response actions. Reactivation is an explicit administrative/database operation and should be audited by the deployment's control process.

Before tenant resolution, Node credential lookup uses a second RLS policy that reveals only the row whose SHA-256 verifier matches the presented 256-bit bearer token. After resolving tenant and device from that row, the ingest transaction acquires a transaction-scoped PostgreSQL advisory lock for the tenant/device pair and re-reads credential generation, hash and revocation status. This orders ingestion against credential rotation/revocation without granting the runtime Relay role UPDATE permission on the credential table. Any future provisioning, rotation or revocation command must acquire the same advisory lock; do not mutate credential rows through an alternate path.

The RLS integration test runs under a separate NOLOGIN NOSUPERUSER NOBYPASSRLS role. It verifies missing tenant context exposes no tenant/device data, transaction-local tenant context is cleared at commit, and the credential-hash-only policy exposes only the credential matching a supplied SHA-256 verifier before tenant resolution. Production integration must additionally grant only the exact table/sequence privileges required by the runtime store.

## Data model and history

The first schema migration separates:

- node_latest_observations: one current value per metric identity for fast fleet views;
- node_observation_history: append-only measurements for every accepted batch, preserving the full versioned observation and the distinct observation, collection and Relay receive timestamps;
- node_ingest_batches: committed batch timeline, from which connectivity intervals can be derived under the configured stale/offline policy;
- node_replay_state: current replay position, updated atomically with ingest history and latest state by the transactional PostgreSQL acceptor.

Unknown/unavailable samples and late-arriving observations remain historical evidence. An older observation does not replace a newer latest value. Exact restart/shutdown/alert/configuration events are not inferred from samples; they require a versioned Node event contract.

### Device self-history API

The PostgreSQL Relay exposes a first read-only history endpoint for a Node to retrieve its own measurements:

```http
GET /v1/nodes/{deviceId}/history?from=2026-12-18T00:00:00Z&to=2026-12-19T00:00:00Z&metric=cpu.utilization&limit=250
Authorization: Bearer <that-device's Node credential>
```

- `from` is inclusive and `to` is exclusive. Both are required RFC3339 timestamps.
- A request may span at most 31 days and must fall inside the tenant's configured history retention window; history-disabled tenants receive HTTP 403.
- A page may contain at most 500 rows (default 250).
- `metric` is an optional exact metric-name filter.
- `nextCursor` is an opaque, stable keyset cursor ordered by `observed_at` and `history_id`. Pass it back with the same device and filters to retrieve the next page.
- The route only returns the device bound to the presented Node credential. Tenant IDs are not accepted from the request. PostgreSQL enforces both tenant and device context with RLS, including a restrictive SELECT policy on history.
- The endpoint rejects reads when tenant `history_enabled` is false and rejects a `from` timestamp older than `history_retention_days`. Ingest also stops appending batch/history rows while history is disabled, but continues updating latest state and replay position.
- Observations include the original versioned observation envelope plus the Relay `receivedAt` timestamp. Unavailable/null samples and late observations are not dropped when history is enabled.
- File-backed Relay mode does not have durable history and returns HTTP 501 for this route. The endpoint is currently for a Node/companion that holds that device's own credential; tenant-wide operator reporting requires a separate principal/team authorization surface and is not implied by this endpoint.

This API is the read side needed by the optional PhoneBox history companion. PhoneBox itself remains outside the storage and credential boundary: the local companion will query Signal over verified TLS and push only a bounded, downsampled value to the local PhoneBox Agent.

Retention is represented by an explicit finite tenant policy. The `signal relay retention purge` command performs a bounded one-off physical purge using the separate least-privilege identity described above; scheduling it for every tenant is an operator/deployment responsibility and is not an embedded Relay daemon. Tenant-wide operator history, multi-Relay concurrency tests, file-to-PostgreSQL import and broader user authorization remain follow-on work. The old file store contained only the latest snapshot and cannot recreate measurements that were never retained.

## Operational gates

PostgreSQL mode uses the transactional credential verifier/acceptor and refuses to start when the schema version is not current; it does not apply DDL at runtime. The long-running service uses SIGNAL_DATABASE_URL and the runtime grants above. One-off `signal relay admin` commands use SIGNAL_ADMIN_DATABASE_URL to create tenants and teams, enroll devices, and rotate/revoke/list credentials. `GET /v1/nodes/{deviceId}/history` is authenticated by that device's Node bearer credential, requires explicit RFC3339 `from`/`to` values, limits each window to 31 days and each page to 500 rows, and returns a stable opaque cursor. It cannot query another device or a whole tenant. Physical purge is available through `signal relay retention purge` using SIGNAL_RETENTION_DATABASE_URL; operators must schedule bounded runs per tenant and repeat when `morePending` is true. The PostgreSQL PhoneBox historical publisher/companion is not enabled yet. Before production fleet use, Signal still needs user/operator-scoped team and fleet history, multi-Relay concurrency tests, backup/restore drills, a tested file-store migration and independent security review. Until those gates pass, keep file mode limited to a single Relay process and do not share its files across instances.
