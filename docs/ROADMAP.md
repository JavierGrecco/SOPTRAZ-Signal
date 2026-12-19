# Roadmap

This roadmap separates architecture work from shipped capabilities. An item is not complete because its schema or design is documented.

## M0 — Project foundation

- [x] Create the independent repository and define system boundaries.
- [x] Define the first observation contract and strict validator.
- [x] Document SOPTRAZ and PhoneBox integration boundaries.
- [x] Document evidence independence and privacy invariants.
- [x] Implement a loopback-only PhoneBox client with an exact agent-version gate for 0.11.7.
- [ ] Select and publish a project license.
- [ ] Add a release/versioning policy and security contact.

## M1 — Single-host proof

- [x] Implement the initial PhoneBox local-state adapter: version check, bounded state read and seven scalar mappings.
- [x] Add unit tests for version rejection, redirection refusal, missing timestamps and unknown CPU values.
- [ ] Run the adapter against an installed PhoneBox Agent 0.11.7 and add sanitized on-disk fixtures from that live test. The current compatibility pin remains source-inspected, not live-certified.
- [x] Wire the adapter into a local Signal Node command with a configurable, sequential polling lifecycle.
- [x] Add an explicit, version-pinned SOPTRAZ `pc-check --json` importer for bounded scalar summaries.
- [x] Expose `signal import-pc-check <file|-> <device-id>` without executing SOPTRAZ.
- [ ] Agree a stable SOPTRAZ export contract; do not depend on internal packages.
- [ ] Create deterministic comparison rules with conflict/partial/stale outcomes.
- [x] Implement a bounded local in-memory latest-observation store with atomic batch validation and stale-sample rejection.
- [x] Implement a bounded, loopback-only PhoneBox fleet publisher client with a fixed push key, a 90-second TTL and a 64 KiB payload cap.
- [x] Wire the publisher into a one-shot single-host CLI lifecycle that collects fresh PhoneBox state and explicitly imports a supplied SOPTRAZ report.
- [x] Build the declarative PhoneBox widget package with exact push-key permission and an install guide.
- [ ] Live-install and verify the widget against PhoneBox Agent 0.11.7 on Android 10+ with a recoverable renderer and desktop/browser panel; retain sanitized fixtures and document that upstream disables plugins on iOS, older Android and Android 10 single-process mode.
- [ ] Verify privacy, size limits, failure handling and compatibility.

**Exit criterion:** a single computer can combine a PhoneBox live snapshot with an explicitly imported SOPTRAZ diagnostic report, show a provenance-aware finding, and render a sanitized summary in PhoneBox. No remote fleet claims yet.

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
- [x] Publish the derived fleet summary only to a loopback PhoneBox Agent on the Relay host, opt-in and refreshed at a bounded interval with fixed push key/TTL.
- [x] Join the local credential registry with Relay latest state so active enrolled-but-never-seen devices appear as unknown/null; exclude revoked credentials from the current fleet projection.
- [x] Keep PhoneBox output on loopback at the Relay host.
- [ ] Add production backup/restore, incident-response and service-management procedures after selecting the production state backend.

**Exit criterion:** multiple Nodes publish safely to one Relay, which renders the current fleet in one central PhoneBox instance. This is a **multi-device, single-administrative-domain** milestone, not multi-tenant isolation.

## M2.5 — Multi-team Relay (planned)

Tracking issue: [#23 — tenant isolation, RBAC and transactional storage](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/23).

- [ ] Introduce server-owned Tenant and Team identities; bind every enrolled device to an immutable tenant/team assignment in the credential registry.
- [ ] Add operator/service identities and tenant/team-scoped roles (tenant admin, team admin, operator, viewer).
- [ ] Enforce tenant scope on every fleet read, ingest, export, PhoneBox publication and credential lifecycle operation; reject cross-tenant access without leaking resource existence.
- [ ] Replace file-backed credentials and replay/latest-state storage with a reviewed transactional shared backend (PostgreSQL candidate); preserve atomic replay sequence + snapshot commit before ACK across Relay instances.
- [ ] Add authenticated central enrollment, rotation and revocation, audit trails, per-tenant quotas/rate limits, backup/restore and migration from the pilot file store.
- [ ] Test two tenants with multiple teams, negative cross-tenant authorization, concurrent sends through two Relay instances and database restart/restore.
- [ ] Complete independent security review and physical multi-Node deployment over real DNS, firewall and TLS paths.

**Exit criterion:** a tenant cannot read, change, publish or administer another tenant's devices or telemetry; multiple Relay instances share transactional state without replay/sequence regressions. Keep file-backed Relay deployments restricted to controlled single-tenant pilots until this milestone is complete.

## M3 — Continuous SOPTRAZ telemetry

- [ ] Implement or adopt a stable SOPTRAZ read-only telemetry export, preferably reusing Field collectors.
- [x] Consume `soptraz.telemetry.v1` snapshot and bounded NDJSON output without coupling to SOPTRAZ internal Go packages; explicit local importer validates and emits `signal.observation.v1` records.
- [x] Add explicit per-device verified-HTTPS Relay forwarding for a finite imported snapshot; the bounded NDJSON importer validates/emits all records locally and sends one newest complete snapshot to the Relay latest-state store.
- [x] Add a live stdin NDJSON bridge that validates one bounded record at a time and forwards every fresh snapshot as its own per-device Relay batch with one session and increasing sequence.
- [x] Enforce platform-specific export semantics: Linux-only process-count and uptime metrics must be `unsupported` on Windows/macOS and cannot be marked unsupported on Linux.
- [ ] Align before/after baseline sessions and repeatable workload windows.
- [ ] Expand evidence correlation only when measurements are comparable.

The upstream exporter command `soptraz telemetry watch --interval 10s --format ndjson` was integrated in [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151), and the Signal consumer paths in [Signal PR #19](https://github.com/JavierGrecco/SOPTRAZ-Signal/pull/19); both are merged into their respective `main` branches. `signal import-soptraz-telemetry` is a finite one-shot import (for NDJSON files, Relay receives only the latest complete snapshot), while `signal watch-soptraz-telemetry` consumes the live Field NDJSON pipe and forwards every validated fresh snapshot as an independent Relay batch. Both paths require explicit per-device credentials and verified HTTPS to send. The live bridge keeps bounded per-record memory and one session/sequence per process; the optional latest-snapshot outbox remains under review in draft PR #20. Stable packaged binaries are a separate release step.

## M4 — Community release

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
