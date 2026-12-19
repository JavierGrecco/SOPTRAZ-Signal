# Roadmap

This roadmap separates architecture work from shipped capabilities. An item is not complete because its schema or design is documented.

## M0 — Project foundation

- [x] Create the independent repository and define system boundaries.
- [x] Define the first observation contract and strict validator.
- [x] Document SOPTRAZ and PhoneBox integration boundaries.
- [x] Document evidence independence and privacy invariants.
- [x] Implement a loopback-only PhoneBox client with an exact Agent-version gate. The source-reviewed allow-list contains 0.11.7 and 0.11.8; neither is live-certified yet.
- [ ] Select and publish a project license.
- [ ] Add a release/versioning policy and security contact.

## M1 — Single-host proof

- [x] Implement the initial PhoneBox local-state adapter: version check, bounded state read and seven scalar mappings.
- [x] Add unit tests for version rejection, redirection refusal, missing timestamps and unknown CPU values.
- [ ] Run the adapter against installed PhoneBox Agent 0.11.7 and 0.11.8 on supported platforms and add sanitized fixtures. Neither version is currently live-certified; Windows/Linux Agent 0.11.8 tests must cover its same-OS-user LocalPeer restriction.
- [x] Wire the adapter into a local Signal Node command with a configurable, sequential polling lifecycle.
- [x] Add an explicit, version-pinned SOPTRAZ `pc-check --json` importer for bounded scalar summaries.
- [x] Expose `signal import-pc-check <file|-> <device-id>` without executing SOPTRAZ.
- [x] Consume the public, versioned SOPTRAZ Field telemetry contract without internal package coupling. Further Field sources remain optional enrichment, not a PhoneBox history prerequisite.
- [ ] Create deterministic comparison rules with conflict/partial/stale outcomes.
- [x] Implement a bounded local in-memory latest-observation store with atomic batch validation and stale-sample rejection.
- [x] Implement a bounded, loopback-only PhoneBox fleet publisher client with a fixed push key, a 90-second TTL and a 64 KiB payload cap.
- [x] Wire the publisher into a one-shot single-host CLI lifecycle that collects fresh PhoneBox state and explicitly imports a supplied SOPTRAZ report.
- [x] Build the declarative PhoneBox widget package with exact push-key permission and an install guide.
- [ ] Live-install and verify the PhoneBox widget on an explicitly supported Agent version, including Android 10+ with recoverable renderer and desktop/browser panel; retain sanitized fixtures and document upstream plugin platform gates.
- [ ] Verify privacy, size limits, failure handling and compatibility.

**Exit criterion:** one PhoneBox host can collect a supported local PC snapshot, retain a bounded local Signal state and render a sanitized summary in its PhoneBox panel. A SOPTRAZ Field report may enrich this path but is not required. No remote history claims yet.

## M2 — Secure multi-machine relay

- [x] Define and strictly validate `signal.node-batch.v1`: bounded body and observation count, per-device identity binding, unique observation IDs and timestamp sanity.
- [x] Add freshness checks and a bounded in-memory replay-ordering primitive for tests.
- [x] Add a bounded single-process file-backed replay checkpoint with an exclusive lock, synced snapshots and restart-recovery tests. This is not multi-instance/database-grade production replay protection.
- [x] Implement a local per-node credential registry with 256-bit one-time tokens, stored SHA-256 verifiers, rotation, revocation and constant-time verification; administration remains local CLI only.
- [x] Implement HTTP identity binding that matches the verified credential to both the URL path and batch envelope.
- [x] Implement TLS Relay ingress and HTTP middleware that invokes the authorization check before replay/fleet mutation.
- [ ] Add a remote/central administrative enrollment workflow; current credential lifecycle commands are local-only.
- [x] Add a combined single-process state snapshot that atomically persists replay position and latest observations together; tests cover restart recovery and replay rejection.
- [x] Wire the combined local state store into authenticated TLS ingress.
- [ ] Replace the single-process file store with reviewed transactional storage for production/multi-instance deployments.
- [x] Add per-node schema, size, rate, freshness, sequence and replay enforcement with bounded concurrency and payload handling.
- [x] Add an opt-in Node HTTPS sender with certificate verification, bearer credentials, session/sequence tracking, strict ACK validation and bounded transient retries.
- [x] Add an optional private per-Node outbox that persists the latest snapshot before send, coalesces newer snapshots during outages, recovers after process restart and clears only after a valid ACK; it is not a historical queue.
- [x] Add a certificate provisioning, trust distribution and credential/TLS rotation runbook.
- [x] Add a deterministic local two-Node TLS integration test for independent credentials/state, cross-device rejection and restart recovery.
- [x] Exercise credential rotation and revocation through TLS ingress across Relay/store restarts; prove superseded and revoked tokens are rejected before state mutation.
- [ ] Validate the Relay from Nodes running on two separate physical hosts over the intended DNS/network/firewall path.
- [x] Derive read-only online/stale/offline/unknown status from Relay receive time; preserve missing metrics as unknown/null and never convert them to zero.
- [x] Aggregate up to 500 device snapshots into a sorted, bounded in-process fleet summary; duplicate/ambiguous metric names fail closed.
- [x] Implement opt-in direct publication of the latest fleet summary to a loopback PhoneBox Agent on the Relay host, with fixed push key/TTL. On PhoneBox Agent 0.11.8 Windows/Linux this only works when the Relay process shares the Agent's OS account; the primary remote-fleet design is a same-user per-host companion.
- [x] Join the local credential registry with Relay latest state so active enrolled-but-never-seen devices appear as unknown/null; exclude revoked credentials from the current fleet projection.
- [x] Keep PhoneBox output loopback-only. Do not expose the Agent's local settings port or route remote Nodes to a PhoneBox Agent.
- [ ] Add production backup/restore, incident-response and service-management procedures after selecting the production state backend.

**Exit criterion:** multiple Nodes publish safely to one Relay and the resulting state can be queried without requiring PhoneBox on the Relay host. PhoneBox presentation is per-host through an opt-in local companion; this is a **multi-device, single-administrative-domain** milestone, not multi-tenant isolation.

## M2.5 — Multi-team Relay and PhoneBox history foundation (partially implemented; production gates open)

Tracking issue: [#23 — tenant isolation, RBAC and transactional storage](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/23). PhoneBox-first companion and widget work is tracked separately in [#31](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/31).

### Delivered on main

- [x] Introduce server-owned Tenant, Team and Device records. Each credential is bound server-side to one device and its tenant/team assignment; the payload cannot choose its tenant.
- [x] Add PostgreSQL schema migrations, tenant Row-Level Security and a credential-hash-only lookup policy.
- [x] Add an explicit PostgreSQL runtime mode with a dedicated least-privilege service identity; runtime does not auto-migrate or fall back to file storage.
- [x] Commit replay position, batch ledger, observation history and latest-state projection transactionally before ACK.
- [x] Add one-off tenant/team/device provisioning and credential rotation/revocation/list commands using a separate administration identity.
- [x] Add bounded device self-history reads with tenant/device RLS, stable cursor pagination and tenant retention checks.
- [x] Add one-off physical retention purge with a separate non-BYPASSRLS identity, bounded chunks and audit events.
- [x] Add a real PostgreSQL 17 schema/RLS integration test covering two tenants, role-limited access, transactional rollback, history pagination, retention and administration.
- [x] Enforce active tenant status on PostgreSQL ingest and device-history reads; block new team creation in inactive tenants and device enrollment into inactive tenants/teams while leaving credential rotation/revocation available for recovery (December 19, 2026).

### Still required before production multi-tenant use

- [ ] Add authenticated human/operator identities (OIDC or equivalent) and enforce tenant/team roles on every administrative, history, fleet, export and team-level PhoneBox operation. Role tables alone are not an authorization system.
- [ ] Add tenant/team fleet inventory and operator-scoped team history APIs; the current history route is device self-history only.
- [ ] Test two independent Relay processes concurrently writing the same device through shared PostgreSQL, including sequence/replay races, credential rotation/revocation and failover.
- [ ] Define and test idempotency for ambiguous ACK delivery so a committed observation cannot be duplicated in historical evidence by a retry under a new session.
- [ ] Define tenant suspension/closure semantics across ingestion, history, enrollment, administration, exports and retention; enforce them consistently.
- [ ] Add a scheduled retention runner per tenant, bounded retry/alerting for `morePending`, quotas and per-tenant rate/storage limits.
- [ ] Test backup/restore, disaster recovery, schema upgrade/rollback strategy and migration from the file-backed pilot. The file store contains only latest state and cannot reconstruct historical measurements.
- [ ] Validate from at least two physical Nodes over real DNS, firewall and TLS paths.
- [ ] Complete independent security review, particularly database role boundaries, RLS session context, tenant isolation, secrets and audit.
- [ ] Add a read-only device-history credential for the local PhoneBox companion, separate from ingest and admin credentials; it must be limited to one device and cannot write or provision. Add team/fleet PhoneBox history only after human/operator authorization and bounded downsampling are in place.

**Exit criterion:** no tenant can read, change, publish or administer another tenant's devices or telemetry; human operator roles are enforced; two or more Relay instances share transactional state without replay/sequence regressions or duplicate historical evidence; backup/restore and migration are proven; and independent security review is complete. Until then, PostgreSQL mode is an opt-in implementation/pilot path, not a production-readiness claim. Keep file-backed Relay deployments restricted to controlled single-process pilots.

## M3 — Optional SOPTRAZ Field diagnostic enrichment

- [ ] Implement or adopt a stable SOPTRAZ read-only telemetry export, preferably reusing Field collectors.
- [x] Consume `soptraz.telemetry.v1` snapshot and bounded NDJSON output without coupling to SOPTRAZ internal Go packages; explicit local importer validates and emits `signal.observation.v1` records.
- [x] Add explicit per-device verified-HTTPS Relay forwarding for a finite imported snapshot; the bounded NDJSON importer validates/emits all records locally and sends one newest complete snapshot to the Relay latest-state store.
- [x] Add a live stdin NDJSON bridge that validates one bounded record at a time and forwards every fresh snapshot as its own per-device Relay batch with one session and increasing sequence.
- [x] Enforce platform-specific export semantics: Linux-only process-count and uptime metrics must be `unsupported` on Windows/macOS and cannot be marked unsupported on Linux.
- [ ] Align before/after baseline sessions and repeatable workload windows.
- [ ] Expand evidence correlation only when measurements are comparable.

The upstream exporter command `soptraz telemetry watch --interval 10s --format ndjson` was integrated in [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151), and the Signal consumer paths in [Signal PR #19](https://github.com/JavierGrecco/SOPTRAZ-Signal/pull/19); both are merged into their respective `main` branches. This remains an optional enrichment adapter and is not on the critical path for PhoneBox history. `signal import-soptraz-telemetry` is a finite one-shot import (for NDJSON files, Relay receives only the latest complete snapshot), while `signal watch-soptraz-telemetry` consumes the live Field NDJSON pipe and forwards every validated fresh snapshot as an independent Relay batch. Both paths require explicit per-device credentials and verified HTTPS to send. The optional latest-snapshot outbox from PR #20 is also merged into `main`; it coalesces newer snapshots and is not a historical queue. Stable packaged binaries are a separate release step.

## M4 — PhoneBox Community release

- [ ] Publish signed/tagged companion releases and checksums.
- [ ] Publish PhoneBox plugin package and installation/uninstallation guide.
- [ ] Add screenshots, compatibility matrix and a precise data-flow/privacy table (Relay host, payload, frequency and opt-out).
- [ ] State the exact PhoneBox Agent versions tested.
- [ ] Request inclusion in PhoneBox's Community add-ons list only after an installable public release exists.
- [ ] Add other presentation adapters only when they add real value.

## Explicit non-goals

- Forking PhoneBox as the default strategy.
- Replacing SOPTRAZ diagnostic modules with Signal collectors.
- Remote commands, repairs, scripts or process/service control.
- Heavy diagnostic scans on a short telemetry interval.
- A full RMM/PSA/ITSM platform or a high-cardinality metrics backend in the first release.


### PhoneBox-first product decision (2026-12-19)

PhoneBox is the primary audience and user-facing surface for the first Signal product. The first differentiated release is persistent, multi-device PC history (24-hour / 7-day windows, last report and honest stale/unknown gaps) rendered inside PhoneBox. Signal owns the retained history and read API; PhoneBox remains local-first and is not a database or identity provider. SOPTRAZ Field is an optional source of deeper diagnostics.

PhoneBox Agent 0.11.8 introduced Windows/Linux local-peer restrictions. The Signal compatibility allow-list contains source-reviewed 0.11.7 and 0.11.8, but must not be described as live-certified until actual installed-Agent tests pass. The local collector/publisher for 0.11.8+ must run under the same OS account as PhoneBox Agent. See [PhoneBox-first issue #31](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/31) and [product strategy](strategy/PHONEBOX-FLEET-HISTORY.md).
