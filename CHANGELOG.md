# Changelog

This project follows semantic versioning after its first tagged release.

## Unreleased

- Initialized SOPTRAZ Signal as an independent companion project.
- Added an opt-in PostgreSQL Relay runtime with tenant/team/device schema, forced tenant RLS, credential-bound transactional ingest, immutable observation history, latest-state projection and replay position committed before ACK.
- Added one-off PostgreSQL tenant/team/device and credential administration using a separate database identity, plus bounded device self-history and a separate least-privilege physical retention purge.
- Added an optional durable per-Node latest-snapshot outbox; this is a coalescing latest-state spool, not a historical queue.
- Enforced active tenant status on PostgreSQL ingestion and device self-history reads; blocked team creation and device enrollment in inactive tenant/team scopes while preserving credential rotation/revocation for recovery. Added integration coverage that rejected suspended-tenant ingest does not advance replay state.
- Documented product positioning, market alternatives, non-goals and prioritized delivery gates; corrected README, architecture, Node guide and roadmap to distinguish shipped capabilities from production prerequisites.
- Added the first versioned Observation, Finding, Node Batch and Fleet Summary schemas.
- Added a strict Go observation decoder and CLI validator.
- Added a loopback-only PhoneBox local-state adapter with an exact 0.11.7 version gate.
- Added tests for PhoneBox version pinning, redirect refusal, timestamps, privacy filtering and unknown metric values.
- Documented source boundaries, PhoneBox maintainer guidance, evidence correlation and security requirements.
