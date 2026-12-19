# PostgreSQL Relay schema bootstrap

This document describes the initial PostgreSQL schema foundation in SOPTRAZ-Signal. It does not mean that the PostgreSQL ingest/store adapter or historical query API has shipped yet. The current relay serve command still uses the single-process file stores.

## Supported database connection

The migration command reads SIGNAL_DATABASE_URL from the service environment. It intentionally does not accept a DSN argument, because command-line arguments can be visible in process listings.

For a local development database, set this protected environment variable before running:

    export SIGNAL_DATABASE_URL=postgres://signal_migrator:REDACTED@localhost:5432/signal?sslmode=disable
    signal relay migrate-postgres

For a remote database, the URL must use sslmode=verify-full; make the database CA available through the normal PostgreSQL/pgx certificate configuration. The Relay refuses remote disable, allow, prefer, or require TLS modes.

Do not put the DSN or password in source control, shell history, service arguments, issue comments or logs. Supply it using a protected service environment/secret manager. Rotate the migration credential after one-off schema bootstrap where operational policy requires it.

## Migration behavior

signal relay migrate-postgres:

1. opens a bounded connection pool and verifies connectivity;
2. acquires a PostgreSQL advisory transaction lock so concurrent startup invocations serialize;
3. creates/reads the signal.schema_migrations ledger;
4. applies every pending numbered migration in order in one transaction;
5. records each applied version in that same transaction.

Migration 0001 creates the tenant/device/credential/replay/history schema. Migration 0002 adds the credential-hash-only lookup policy required to identify a tenant from a Node bearer token without trusting tenant data in the request. Do not edit released migration files; ship later changes as a new numbered migration.

A failed statement rolls back the schema changes and version record together. The command is safe to run again after a successful migration. A database schema newer than the binary fails closed.

Run migrations with a dedicated database owner/migration identity. The production Relay role must be a separate non-owner role without SUPERUSER or BYPASSRLS. Do not run the application as the migration/schema-owner role.

## Tenant isolation contract

Tenant-owned tables enable and force PostgreSQL Row-Level Security. Each tenant transaction must set its own tenant identity inside that transaction before accessing data:

    SELECT set_config('signal.tenant_id', '<trusted-server-side-tenant-uuid>', true);

The third argument true makes the setting transaction-local. Never set a connection-global tenant variable on a pooled connection. The tenant UUID must come from the server-side authenticated principal or credential/device record; it must never be accepted from a Node batch body or an untrusted request parameter.

Before tenant resolution, Node credential lookup uses a second RLS policy that reveals only the row whose SHA-256 verifier matches the presented 256-bit bearer token. After resolving tenant and device from that row, the ingest transaction acquires a transaction-scoped PostgreSQL advisory lock for the tenant/device pair and re-reads credential generation, hash and revocation status. This orders ingestion against credential rotation/revocation without granting the runtime Relay role UPDATE permission on the credential table. Any future provisioning, rotation or revocation command must acquire the same advisory lock; do not mutate credential rows through an alternate path.

The RLS integration test runs under a separate NOLOGIN NOSUPERUSER NOBYPASSRLS role. It verifies missing tenant context exposes no tenant/device data, transaction-local tenant context is cleared at commit, and the credential-hash-only policy exposes only the credential matching a supplied SHA-256 verifier before tenant resolution. Production integration must additionally grant only the exact table/sequence privileges required by the runtime store.

## Data model and history

The first schema migration separates:

- node_latest_observations: one current value per metric identity for fast fleet views;
- node_observation_history: append-only measurements for every accepted batch, preserving the full versioned observation and the distinct observation, collection and Relay receive timestamps;
- node_ingest_batches: committed batch timeline, from which connectivity intervals can be derived under the configured stale/offline policy;
- node_replay_state: current replay position, updated atomically with ingest history and latest state by the future PostgreSQL acceptor.

Unknown/unavailable samples and late-arriving observations remain historical evidence. An older observation does not replace a newer latest value. Exact restart/shutdown/alert/configuration events are not inferred from samples; they require a versioned Node event contract.

Retention is represented by an explicit tenant policy. Historical read endpoints, retention enforcement jobs, tenant-aware administrative authorization, file-to-PostgreSQL import, and CLI selection/wiring of PostgreSQL for relay serve are follow-on implementation work. The old file store contained only the latest snapshot and cannot recreate measurements that were never retained.

## Operational gates

Before production use, the PostgreSQL backend still needs its transactional credential verifier/acceptor, bounded and paginated history reads, retention enforcement, least-privilege runtime grants, two-tenant integration tests for actual ingest/read paths, concurrent multi-Relay tests, backup/restore drills, a tested file-store migration and independent security review. Until those gates pass, keep file mode limited to a single Relay process and do not share its files across instances.
