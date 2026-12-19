# Product positioning and market strategy

Decision memo — 2026-12-19

## Executive decision

**SOPTRAZ Signal should become the persistent history and evidence companion for PhoneBox first**, while remaining an independent, self-hostable service. SOPTRAZ Field and selected external monitoring sources are optional enrichment paths, not prerequisites for the main PhoneBox workflow.

Signal's job is to extend PhoneBox with durable, multi-device history and honest temporal/evidence context—not duplicate its live monitoring, panel, widgets, controls or automation. It should not become another RMM, general-purpose infrastructure monitor, or APM/observability platform.

The first PhoneBox user question is:

> What happened to this computer over the last 24 hours or 7 days, when did it last report, and which gaps or changes should I investigate?

The underlying evidence question remains:

> What was observed, by which source and collector, at what time, with what freshness and limitations, and what can we responsibly conclude?

This positioning follows the repository's existing strengths: explicit source provenance, separate observation/collection/receive timestamps, availability and coverage semantics, privacy allow-lists, and findings that do not claim corroboration or causality without evidence.

## Target users and first use case

Initial users:
- Existing PhoneBox users who want persistent host history beyond a live panel's short chart window.
- Homelab operators with several PCs/servers and one or more PhoneBox panels.
- Small IT teams that want a lightweight, self-hosted history and a familiar mobile presentation.

MSPs and larger IT teams become a later segment, after human/operator identity, team-scoped history, audit and tenant isolation are production-reviewed.

The first useful workflow is PhoneBox history:
1. Install an opt-in local Signal companion beside PhoneBox Agent, under the same OS account.
2. Collect only version-allow-listed PhoneBox PC metrics and send them to a self-hosted Signal Relay over verified TLS.
3. Preserve source, Agent/adapter version, observed/collection/receive times, metric unit, availability and limitations.
4. Query the authenticated device's bounded 24-hour or 7-day history and downsample it for PhoneBox's push-value limit.
5. Publish the result to the local PhoneBox Agent using a declarative, read-only widget.
6. The technical vertical slice is device self-history. The adoption-facing milestone is a PhoneBox fleet-history panel on a selected display host: last report/freshness for several authorized devices, with a 24-hour or 7-day drill-down.

The fleet view requires a presentation bridge under the same OS account as the display host's PhoneBox Agent, a separate read-only team-scoped credential, and human/operator RBAC. Do not reuse Node ingest credentials as panel credentials or release a multi-device read API before cross-tenant/team negative tests pass.

SOPTRAZ Field is an optional source of deeper one-shot or continuous diagnostic context. The main PhoneBox history experience must function without it.

Do not begin with a generic dashboard builder. The first UX should answer a real troubleshooting question with a compact device timeline and incident/evidence view.

## Product boundary: PhoneBox-first, not PhoneBox-only

PhoneBox is the primary distribution and user-experience target. Signal still owns its own database, identity model, history API and read-only bridge; PhoneBox is neither a storage dependency nor an authentication authority. A PhoneBox installation is optional at the system level, but it is not an optional afterthought in the first product roadmap.

Build:
- Persistent history for a deliberately small set of PhoneBox PC metrics.
- A local same-user companion that reads PhoneBox locally and pushes historical projections back locally.
- A PhoneBox declarative widget for bounded historical ranges, freshness and gaps.
- A device self-history path as the technical vertical slice, then a PhoneBox fleet-history panel only after human/operator RBAC and team-scoped read credentials.

Do not build:
- Another PhoneBox-like live monitor, generic dashboard editor, touch-control framework or rules engine.
- A network-facing PhoneBox Agent proxy or a plugin that fetches remote APIs.
- Remote commands, shell, patching, arbitrary scripts or process/service control.
- A SOPTRAZ Field dependency for the core PhoneBox history workflow.

## Market map and competitive decision

The market divides into categories with mature products. We should integrate with them rather than copy their broad feature sets.

| Category | Examples | What they already do well | Signal decision |
|---|---|---|---|
| RMM / endpoint operations | NinjaOne, Atera, Tactical RMM | Endpoint inventory, remote access, patching, scripts, automation, technician workflows | Do not build remote shell, remote control, patch deployment or ticketing in the first product. Integrate as a read-only evidence source or destination. |
| Infrastructure monitoring | Zabbix, Checkmk, Netdata | Host/network/service monitoring, checks, metrics, alerting, dashboards, broad integrations | Do not compete on number of checks, SNMP coverage, dashboards or alert rule count. Accept curated events/metrics and link back to the source of truth. |
| Observability / metrics platforms | Prometheus, Grafana, Datadog, OpenTelemetry ecosystem | Time-series querying, metrics/logs/traces, alerting, service maps, cloud/APM workflows and managed storage | Do not build a high-cardinality metrics backend or generic APM. Provide a low-friction bridge and export normalized evidence. |
| Diagnostic and evidence tools | SOPTRAZ Field and focused domain tools | Deep, source-specific diagnostic information and technical interpretation | Preserve diagnostic ownership in the source tool; Signal links the evidence across time, devices and customers. |

### Public commercial signals (checked 2026-12-19)

Published prices vary by plan, billing term, usage and region; these are orientation points, not a price-equivalence study.

- Zabbix describes itself as 100% open source under AGPLv3 and offers broad agent, agentless, network and application collection. This makes it a strong integration target, not a market gap to recreate: https://www.zabbix.com/features
- Checkmk's current public page lists Community as free, Pro from €190/month billed annually and Ultimate from €275/month billed annually; Ultimate advertises multi-tenancy and data segregation: https://checkmk.com/pricing
- Grafana Cloud lists a free tier with usage limits, Pro from $19/month plus usage, and Enterprise from a $25,000/year spend commitment. Billing varies by telemetry/product unit: https://grafana.com/products/cloud/ and https://grafana.com/docs/grafana-cloud/platform/pricing-and-usage/
- Datadog lists Infrastructure Pro at $15 per host/month and Enterprise at $23 per host/month on annual billing; its list pricing is a useful signal of the premium for a broad managed observability suite: https://www.datadoghq.com/pricing/list/
- Fleet's public pricing lists Free at $0/host/month and Premium at $7/host/month billed annually, in a device-management and endpoint-security context: https://fleetdm.com/pricing
- Atera describes a per-technician pricing model rather than per-device pricing: https://support.atera.com/hc/en-us/articles/209358127-What-is-your-pricing-model
- NinjaOne describes RMM capabilities including remote command execution, scripts, services, file access and customizable performance/application monitors, while directing buyers to a custom quote: https://www.ninjaone.com/rmm/cloud/
- Tactical RMM documents monitoring, remote shell, file and registry access, patch management and scripting. Its published license explicitly says it is not an open-source software license: https://docs.tacticalrmm.com/ and https://docs.tacticalrmm.com/license/
- Prometheus explicitly warns that its sampled time-series model is not intended for 100% accurate per-request billing. This reinforces the need to keep a separate auditable event/evidence contract rather than treating monitoring samples as a complete event ledger: https://prometheus.io/docs/introduction/overview/
- OpenTelemetry Collector is designed to receive, process and export telemetry through configurable pipelines, including retries, batching, encryption and sensitive-data filtering. Signal should reuse that ecosystem where practical rather than inventing a competing telemetry transport: https://opentelemetry.io/docs/collector/

## Differentiation we can defend

1. **Evidence provenance by default.** Every observation retains producer, component/version, adapter/version, collector family, measurement path, independence group, timestamps, scope, coverage and limitations.
2. **Honest temporal semantics.** Keep observedAt, collectedAt and receivedAt separate. Do not turn missing, unsupported, unknown or unavailable into zero. Preserve late samples without allowing them to roll back latest state.
3. **Explicit evidence relationships.** A finding must say whether evidence is single-source, corroborating or conflicting; carry confidence and limitations; and avoid causal claims unless a defined rule and evidence support them.
4. **Local-first and privacy-bounded collection.** Collect only allow-listed fields, keep remote commands out of scope, and make upload destinations explicit.
5. **Customer isolation and portability.** Tenant/team/device authorization, auditable operations, bounded retention, exportable records and self-hosted deployment options should be first-class.

These qualities are more defensible than competing on the quantity of checks or the breadth of remote-control features.

## Product boundaries

### Build

- A robust Observation, Event and Finding contract with explicit versions and provenance.
- A tenant/team/device identity and authorization model, including operator identities and audit.
- Device and team evidence timelines, bounded history queries and exports.
- A small, explicit incident/evidence workflow: attach evidence, annotate, relate observations, preserve uncertainty and export a case.
- Read-only integrations with SOPTRAZ, PhoneBox and selected monitoring/RMM platforms.
- Optional OpenTelemetry interoperability and a documented import/export contract.
- Safe deployment and operations: database migrations, backup/restore, retention scheduling, metrics for Signal itself and upgrade procedures.

### Integrate; do not recreate

- Remote access, remote shell, script execution, software deployment, patching and endpoint control.
- Generic network discovery, SNMP polling and large catalogues of monitoring checks.
- General-purpose dashboards, alert engines, logs search, traces/APM and long-term high-cardinality metrics.
- SSO identity providers, ticketing systems and notification delivery. Signal should use established standards/providers.

### Explicit non-goals

Signal is not a replacement for SOPTRAZ Field, PhoneBox, an RMM, a SIEM, an APM, a CMDB or a complete monitoring platform. It does not remotely repair or control endpoints.

## Architecture direction

- Keep the current Go Relay and versioned Observation contract as the core.
- Add a versioned **Signal Event** contract for discrete events (restart, alert state, configuration change, enrollment/revocation, diagnostic run lifecycle). Do not infer those events from metric samples.
- Keep PostgreSQL as the first shared transactional store; complete isolation, concurrency and restore validation before offering it as a production multi-tenant service.
- Add tenant/team/operator authorization before any team-wide or tenant-wide API. Device credentials must never be treated as human operator identities.
- Treat `node_latest_observations` as a fast projection, not the source of a full historical audit. Preserve immutable event/batch evidence and define idempotency explicitly.
- Use OpenTelemetry/Prometheus-compatible import/export where it adds interoperability, while keeping Signal's richer evidence envelope as its own contract.
- Keep PhoneBox as an optional presentation target, never a required storage or identity layer.

## Prioritized delivery plan

### P0 — Correctness and production boundary

- Enforce tenant, team and device status in every relevant path.
- Add real two-Relay PostgreSQL concurrency tests, including same-device replay races and credential rotation/revocation races.
- Define and test idempotent batch delivery so an ambiguous ACK cannot silently duplicate historical evidence.
- Update all architecture, runbook and roadmap documents to agree with the shipped implementation.
- Add backup/restore and file-to-PostgreSQL migration drills.
- Complete independent threat modelling and security review of RLS context, database roles, secrets and tenant isolation.

### P1 — First differentiating product

- Add authenticated human/operator identity (OIDC or equivalent) and role enforcement.
- Add tenant/team device inventory and authorized team history queries.
- Add a device evidence timeline and an incident/evidence packet export.
- Add auditable annotations and explicit relationships between observations, findings and events.
- Add retention scheduling/monitoring, quotas and per-tenant operational limits.

### P2 — Interoperability and usability

- Add one supported Zabbix or Prometheus integration based on a concrete customer workflow.
- Add OpenTelemetry ingest/export where semantic mapping is sound; document lossiness instead of pretending every OTel point is a Signal diagnostic observation.
- Add PhoneBox historical projection only after operator authorization and downsampling are complete.
- Add installable, signed releases, licence, version policy, upgrade and rollback documentation.

### P3 — Scale only after validation

- Validate on at least two physical Nodes and two Relay instances.
- Measure storage and query costs per device/metric/retention period.
- Introduce rollups/downsampling only with documented preservation of raw evidence and provenance.
- Consider managed hosting only after self-hosted security and operations are repeatable.

## Go-to-market hypotheses to validate

1. MSPs and small/mid-sized IT teams will pay for less time spent assembling diagnostic context and more defensible incident records, not for another CPU chart.
2. SOPTRAZ/PhoneBox users are the lowest-friction initial audience; external monitoring integrations expand reach later.
3. Self-hosted deployment and per-device pricing may fit the initial audience better than a telemetry-ingestion pricing model, but this must be tested with interviews and actual usage data.
4. The first paid value should be team history, auditability, customer separation, case export and retention controls—not remote-control features.

Validate these hypotheses with 5–10 target-user interviews and a concierge pilot before fixing packaging or price.

## Success metrics

- Time from incident report to a shareable evidence packet.
- Percentage of observations with complete provenance and valid freshness metadata.
- Percentage of findings that clearly state source, confidence, limitations and evidence relationship.
- Rate of cross-tenant authorization denials in automated negative tests (zero successful cross-tenant accesses).
- Number of active devices and teams with useful history, not just enrolled agents.
- Storage/query cost per active device per month.
- Integration reliability and percentage of dropped/rejected samples with actionable reasons.

## Current implementation status (2026-12-19)

`main` includes file-backed pilot mode, optional durable latest-snapshot Node outbox, PostgreSQL tenant/team/device schema, transactional ingest, device self-history, one-off tenant/device/credential administration and one-off physical history purge. The last integration CI run at the time of this memo passed Ubuntu, Windows, macOS and PostgreSQL 17 schema/RLS.

It does **not** yet include human/operator authentication, enforced tenant/team RBAC APIs, team/fleet history, two-Relay concurrency certification, a PhoneBox historical bridge, an event contract, a scheduled retention runner, tested backup/restore, tested file migration or independent security review. Do not describe the current PostgreSQL work as a production-ready multi-tenant RMM or fleet service.

## Decision record

Do not expand the product surface into remote administration or generic monitoring in the next milestone. Finish the correctness gates, then build operator-authorized team evidence history and a useful evidence packet. Revisit broader integrations only when a named user workflow justifies them.
