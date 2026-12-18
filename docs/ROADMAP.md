# Roadmap

This roadmap separates architecture work from shipped capabilities. An item is not complete because its schema or design is documented.

## M0 — Project foundation

- [x] Create the independent repository and define system boundaries.
- [x] Define the first observation contract and strict validator.
- [x] Document SOPTRAZ and PhoneBox integration boundaries.
- [x] Document evidence independence and privacy invariants.
- [ ] Select and publish a project license.
- [ ] Add a release/versioning policy and security contact.

## M1 — Single-host proof

- [ ] Implement a read-only PhoneBox local-state adapter (loopback only; extract `pc` allow-list).
- [ ] Add sanitized fixtures from supported PhoneBox Agent versions.
- [ ] Add explicit SOPTRAZ report import for `pc-check --json` and selected specialist reports.
- [ ] Agree a stable SOPTRAZ export contract; do not depend on internal packages.
- [ ] Normalize a small metric set with units, scope and availability.
- [ ] Create deterministic comparison rules with conflict/partial/stale outcomes.
- [ ] Implement a local Signal Node and in-memory state store.
- [ ] Push a bounded `soptraz.signal.fleet` value to a local PhoneBox Agent.
- [ ] Build the declarative PhoneBox widget and install guide.
- [ ] Verify privacy, size limits, failure handling and compatibility.

**Exit criterion:** a single computer can combine a PhoneBox live snapshot with an explicitly imported SOPTRAZ diagnostic report, show a provenance-aware finding, and render a sanitized summary in PhoneBox. No remote fleet claims yet.

## M2 — Secure multi-machine relay

- [ ] Implement TLS Relay ingress and per-node credentials.
- [ ] Add node enrollment, rotation and revocation.
- [ ] Add schema, size, rate, freshness, sequence and replay checks.
- [ ] Track last-seen and stale/offline states without converting missing data to zero.
- [ ] Aggregate several devices and expose a fleet summary.
- [ ] Keep PhoneBox output on loopback at the Relay host.
- [ ] Add deployment, backup and incident-response documentation.

**Exit criterion:** multiple Nodes publish safely to one Relay, which renders the current fleet in one central PhoneBox instance.

## M3 — Continuous SOPTRAZ telemetry

- [ ] Implement or adopt a stable SOPTRAZ read-only telemetry export, preferably reusing Field collectors.
- [ ] Consume versioned NDJSON/snapshot output without coupling to SOPTRAZ internal Go packages.
- [ ] Define per-platform metric semantics and coverage.
- [ ] Align before/after baseline sessions and repeatable workload windows.
- [ ] Expand evidence correlation only when measurements are comparable.

The proposed command `soptraz telemetry watch --interval 10s --format ndjson` is not available yet; it is a contract target, not a current dependency.

## M4 — Community release

- [ ] Publish signed/tagged companion releases and checksums.
- [ ] Publish PhoneBox plugin package and installation/uninstallation guide.
- [ ] Add screenshots, compatibility matrix and data-flow/privacy table.
- [ ] Request inclusion in PhoneBox's Community add-ons list.
- [ ] Add other presentation adapters only when they add real value.

## Explicit non-goals

- Forking PhoneBox as the default strategy.
- Replacing SOPTRAZ diagnostic modules with Signal collectors.
- Remote commands, repairs, scripts or process/service control.
- Heavy diagnostic scans on a short telemetry interval.
- A full RMM/PSA/ITSM platform or a high-cardinality metrics backend in the first release.
