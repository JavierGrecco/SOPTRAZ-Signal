# Product and community strategy: fleet history with PhoneBox

**Status:** proposed execution strategy, based on the current Signal implementation and PhoneBox maintainer guidance.
**Decision owner:** SOPTRAZ Signal maintainers.
**Scope:** SOPTRAZ-Signal only. This document does not authorize changes to PhoneBox or SOPTRAZ Field.

## 1. The contribution we should make

SOPTRAZ Signal should become the **persistent history and fleet-context companion for PhoneBox**, delivered as an open, self-hostable service with a small local bridge and declarative PhoneBox widget.

PhoneBox is the primary product audience, workflow and presentation surface. SOPTRAZ Field and other producers are optional enrichment sources. Signal must still run without PhoneBox so its history remains queryable and reusable, but the first release should be designed around a PhoneBox user asking: "Which computers last reported, and what happened on a selected computer over the last day or week?"

The useful contribution is not another live dashboard, another system monitor, or a clone of PhoneBox's widgets. It is the durable, multi-device history PhoneBox intentionally does not need to own:

- preserve accepted measurements over time, not just the most recent snapshot;
- answer what changed, when it changed, how confident the reading is, and which source produced it;
- follow many devices across teams without mixing their data;
- preserve gaps, late readings, unknown values and source limitations instead of silently converting them into healthy-looking numbers;
- expose bounded, documented read APIs so dashboards and other tools can present the history without owning the database.

This makes Signal useful as a PhoneBox companion first, while keeping the Relay, database and read APIs independent of PhoneBox. PhoneBox is not a runtime dependency or source of truth: Signal owns its own history and pushes only presentation-ready values back to each local PhoneBox Agent.

### The PhoneBox gap Signal should fill

PhoneBox already does the live-panel job well: local PC monitoring, CPU/GPU/RAM/disk/network/ping widgets, charts, rich touch controls, automation and focused histories for particular features. Signal should not add a second live monitor or try to absorb PhoneBox's readers, settings or control deck.

The specific gap worth validating is **persistent, queryable history across devices and time windows**, with one consistent meaning for sample time, last report, stale gaps and source limitations. PhoneBox has short-lived panel charts and purpose-built histories for selected features; Signal can provide a common history service for the PC observations it is allowed to collect, then make the result visible inside PhoneBox.

The initial product should deliberately be modest: 24-hour and 7-day history for a small allow-list of host metrics, a useful "last reported" indicator, honest empty/stale states, and a bounded chart payload. It should not promise a general time-series platform or a universal history for every PhoneBox widget.

## 2. Positioning and product boundaries

### What Signal owns

1. **Collection contracts:** versioned, source-aware observation and event envelopes.
2. **Trust and transport:** device identity, per-device credentials, replay protection, TLS, bounded ingestion and explicit source provenance.
3. **Historical truth:** immutable accepted observations, ingest timeline, latest-state projections and retention.
4. **Fleet semantics:** tenant/team/device isolation, availability, freshness and connectivity intervals with honest uncertainty.
5. **Read and export surfaces:** bounded time-range queries, stable pagination, exports and presentation adapters.
6. **Evidence-aware analysis:** trends, changes, anomalies and cross-source comparison only where measurements are semantically comparable.

### What Signal must not become

- Not a replacement for PhoneBox's local reader, widget, settings, notification or computer-control architecture.
- Not a fork or vendored copy of PhoneBox.
- Not a diagnostic engine that duplicates SOPTRAZ Field's platform-specific checks.
- Not a remote shell, command runner, process controller or general-purpose agent-control plane.
- Not a mandatory cloud account or a service that silently uploads local device data.
- Not a generic time-series database pretending to replace every existing telemetry platform.
- Not an analytics product that treats correlated readers as independent confirmations.

### Initial users and use cases

Start with technically capable home-lab operators, small IT teams and field/support teams that need a modest, self-hosted history across a mixed fleet. Prioritize:

- inspect one device's CPU, memory, network, temperature and other supported metrics over a chosen time window;
- compare the current value with its recent baseline;
- see when a device last reported and reconstruct policy-based online/stale/offline periods;
- review changes around a maintenance action or incident;
- distinguish a real zero from unavailable, unsupported, stale or missing data;
- compare sources without counting two adapters of the same underlying OS counter as independent evidence.

Do not promise enterprise SSO, unlimited retention, huge-scale ingestion or automatic root-cause analysis until those capabilities are implemented and tested.

### Product sequence: prove one device, then deliver the fleet value

There are two different milestones, and we should not confuse them:

- **Technical vertical slice:** one device can be collected, persisted, queried and rendered in PhoneBox with correct freshness and gap semantics. This validates the adapter and storage path.
- **Adoption-facing product:** a selected PhoneBox panel displays the authorized fleet: several devices' last-report/freshness state, with a drill-down into each device's 24-hour or 7-day history. This is the feature that goes beyond PhoneBox's built-in live monitoring.

The fleet view needs a presentation bridge on the chosen PhoneBox display host. Each source host still runs a local collector beside its own PhoneBox Agent to read its local PC metrics. The selected display host runs the presentation bridge under the same OS account as its local Agent; that bridge queries a team-scoped read-only history API and pushes only the bounded result to the local Agent. These roles may share one executable but must use separate credentials and clear permission scopes.

A device-scoped read credential is sufficient for the first vertical slice. A multi-device fleet panel requires human/operator identity and team-scoped read authorization. Do not reuse a Node ingest token as a dashboard credential, and do not expose team/fleet reads until those controls exist and pass negative cross-tenant/team tests.

## 3. Why PhoneBox is a strong integration, and how to respect it

PhoneBox's strengths are its local-first model, polished panel, configurable widgets, and practical integrations. Its privacy policy states that PhoneBox has no accounts or servers of its own, no telemetry and no analytics. That should remain true whether Signal is installed or not.

We already completed the right first step: the maintainers answered our architecture questions in [PhoneBox issue #1993](https://github.com/ersinkoc/phonebox/issues/1993#issuecomment-7840450007). They confirmed that a companion may read the local agent's `GET /api/state` and post one value to `/api/push/{key}`; they recommended retaining only `pc`, checking `GET /api/info` for the exact agent version, and treating the push API as the stable add-on surface. They explicitly noted that `/api/state` is not a stable external contract. They also described the prerequisites for a later Community add-ons listing.

This is useful technical guidance, not an endorsement, partnership, release approval or promise of a stable `/api/state` schema.

### Integration contract

Keep the following two local roles and one remote history service:

```text
Each source computer
  PhoneBox Agent --loopback, version-gated--> Signal Edge Companion
                                                  │
                                                  │ per-device ingest credential + TLS
                                                  ▼
                                          Signal Relay + PostgreSQL
                                                  ▲
                                                  │ team-scoped, read-only history API
                                                  │
Selected PhoneBox display computer
  PhoneBox Agent <--loopback, push value-- Signal Display Bridge
          │
          ▼
  declared pushed value → declarative widget → phone / panel
```

The Edge Companion runs beside every PhoneBox Agent whose metrics are collected. The Display Bridge runs only on each selected PhoneBox host that should present history. They may be one executable with separate modes, but must use distinct credentials and permission scopes. Both local roles must run as the same OS account as their co-located PhoneBox Agent on Windows/Linux Agent 0.11.8+.

The first local PhoneBox-to-Signal adapter and single-host fleet publisher already exist in Signal, but are not live-certified. The code allow-list currently admits only Agent 0.11.7. That version has been source-inspected but not tested against an installed Agent. PhoneBox 0.11.8 was published on 2026-12-19 and its local-peer hardening has not been validated with Signal; do not add 0.11.8 to the allow-list or claim compatibility until we have real, sanitized fixtures and smoke tests.

**Important 0.11.8 deployment constraint:** on Windows and Linux, the updated Agent's loopback listener refuses connections from programs owned by a different OS account. The local Signal collector and the local Signal-to-PhoneBox publisher therefore need to run as the same OS user as PhoneBox Agent. A system-wide Relay service running under a separate service account must not directly read or push to that Agent. Do not weaken or bypass PhoneBox's LocalPeer check. macOS behaviour is different and must be tested separately.

The next integration increment is a *per-host local companion* beside each PhoneBox Agent. It should run under the Agent's account, read only the allow-listed local metrics, send them to Signal over verified TLS, then retrieve authorized historical summaries from Signal with a read-only scoped credential and push a bounded, downsampled value to that same local PhoneBox Agent. Remote Nodes never connect to PhoneBox; a central Relay cannot reach a remote Agent through its own loopback address.

The current declarative PhoneBox plugin API deliberately cannot make HTTP requests, execute sidecars or hold secrets. Do not try to bypass that boundary. Signal performs all network I/O; the PhoneBox plugin reads only the exact pushed key and renders it. Use the local loopback push path, never send a PhoneBox phone key or global webhook key to a Node, and never let remote Nodes call PhoneBox webhooks.

### What “official integration” can honestly mean

PhoneBox's README says Community add-ons are created and maintained by their authors; PhoneBox does not review or ship them. Therefore our practical first target is:

**A maintainer-accepted entry in PhoneBox's Community add-ons table**, after we satisfy its stated release, privacy, compatibility, installation and uninstallation requirements.

That is a real upstream contribution and public visibility, but it is not a claim that PhoneBox endorses Signal, maintains Signal, or bundles it in the product. Do not ask for a partnership or special treatment. Earn the listing with a release that users can install and remove safely.

Only propose a PhoneBox core change if a concrete limitation remains after using the supported local API and declarative plugin boundary. The preferred upstream change, if one becomes necessary, is a narrow, versioned, read-only export contract for PC metrics—not a fork, a general remote plugin capability or a new credential path.

## 4. The technical product we should build

### Two complementary data views

- **Latest state:** one current value per device and metric identity, optimized for the fleet overview and current-state widgets.
- **Historical truth:** append-only observations from every accepted batch, plus an append-only ingest-batch ledger.

The history is the source of truth for trends. Latest state is a projection that can be rebuilt. Older or late-arriving observations remain queryable but cannot roll the current value backwards.

Keep separate clocks for source observation, source collection, Node batch send and Relay receipt. Store availability and coverage explicitly. A missing reading must never be written as zero. Connectivity intervals are derived from receive timestamps and configured freshness thresholds; label them as policy-derived estimates, not exact physical disconnect times.

### Required first read API

After the PostgreSQL transaction path is real, expose a read-only, versioned history surface with:

- mandatory authenticated tenant scope and server-side device/team authorization;
- exact metric identity and explicit bounded `from` / `to` times;
- maximum response rows/bytes and stable cursor pagination;
- separate source/collection/receive timestamps, value, unit, availability, coverage and provenance;
- optional server-side downsampling for chart views, with an explicit aggregation method and sample count;
- a fleet timeline endpoint for latest state and policy-derived connectivity;
- no raw secrets, command arguments, prompts, clipboard contents, user session text or arbitrary local paths.

Do not make a broad unauthenticated history endpoint. Do not accept tenant IDs from a Node payload or trust a tenant supplied by a PhoneBox widget. The authenticated server-side principal determines the scope.

### Retention and cost discipline

Define finite, configurable retention per tenant before production onboarding. Use a bounded cleanup process, query time limits, storage quotas and observable usage metrics. Add rollups/downsampling only after the raw-history semantics and storage benchmarks are tested. Do not retain everything forever by accident; do not silently disable history when a policy is absent.

### Open contracts and interoperability

Keep the Node batch contract versioned and source-neutral. Publish JSON Schema, examples, timestamp/unit rules, compatibility policy and a small adapter guide. Avoid making PhoneBox's private state envelope the Signal data model. Treat the PhoneBox adapter as one producer among many.

Future adapters and exports may include OpenTelemetry/OTLP, Prometheus-compatible export or other public JSON interfaces, but those should follow the working PostgreSQL and read-API path. Do not widen scope now by implementing several competing transports.

## 5. Delivery strategy and gates

The work is intentionally sequenced so we have a useful, testable product at every stage.

### Stage A — Make retained history real (current priority)

1. Finish and review the PostgreSQL schema/migration foundation already proposed in the Signal work branch.
2. Implement transaction-aware credential validation, replay protection, batch ledger, immutable observation inserts and latest-state projection in one transaction; ACK only after commit.
3. Prove two Relay instances can ingest to the same PostgreSQL database without duplicate history or sequence regression.
4. Add bounded tenant-scoped historical reads, keyset pagination and a finite retention job.
5. Test tenant RLS using a least-privilege runtime role, cross-tenant negative cases, late observations, unavailable samples, rollback, rotation/revocation races, backups and file-store migration.

**Exit gate:** actual PostgreSQL-backed Node ingestion, historical reads and retention pass CI and integration tests. A schema-only migration is not this milestone.

### Stage B — A useful Signal history experience

1. Add a small, read-only query interface (CLI first) for a device/metric/time window.
2. Add a fleet history view or export that makes last-seen, availability and trends understandable.
3. Validate downsampling and query limits with representative data and a multi-device fixture.
4. Publish example queries and sanitized fixture datasets.

**Exit gate:** an operator can answer “what changed on this device over this period?” without relying on a PhoneBox session being open.

### Stage C — Primary PhoneBox history experience

1. Build local Edge Companion and Display Bridge modes in this Signal repository. The Edge mode runs beside each source PhoneBox Agent; the Display mode runs on each selected PhoneBox panel host. Both run under the same OS account as their local Agent, never inside the plugin sandbox.
2. Store separate per-device ingest and read-only presentation credentials in protected local secret files; verify TLS, protect files with OS permissions and never log secrets.
3. Query only the authenticated device's bounded history for the first vertical slice. Once operator/team RBAC is implemented, allow the Display Bridge to query only its authorized team scope; enforce row/byte limits and downsample server-side with explicit aggregation semantics.
4. Publish a versioned, namespaced value to the local Agent over loopback with a short TTL; publish nothing when the feature is disabled or authorization fails.
5. Make the PhoneBox widget show 24-hour and 7-day views, last report time, and honest empty/stale/unsupported states. Keep PhoneBox's own live charts and controls untouched.
6. Test the bridge under the same and different OS users, service restart, TLS failure, expired/revoked credentials, TTL expiry, disable/uninstall, unsupported Agent versions, and Android/desktop/browser plugin execution constraints.
7. Only after single-device history works, add a multi-device/team view backed by explicit operator identity and team authorization.

This PhoneBox widget is the **primary customer-facing Signal experience**, but it remains an optional install: PhoneBox works without Signal, and Signal's history API remains usable without a PhoneBox panel.

**Exit gate:** the device-history vertical slice and the adoption-facing multi-device fleet panel work end-to-end against installed, explicitly supported PhoneBox Agent versions. The fleet view must use a separate team-scoped read-only principal, human/operator RBAC and passing cross-team/tenant negative tests. Repeatable compatibility, same-user, expiry, opt-out and privacy tests are required before a Community listing.

### Stage D — Earn community adoption

1. Choose and add a project licence before asking users to redistribute the code or plugin. Until then, do not advertise the widget as freely reusable.
2. Publish a tagged Signal release with checksums, a reproducible install and uninstall path, screenshots, tested PhoneBox versions, sample data and a privacy/data-flow page.
3. State exactly what leaves each computer: selected metric values, device identity, time range, relay hostname, polling frequency and opt-out steps. State what remains local.
4. Once those items are true, submit a focused PR to PhoneBox that changes only its Community add-ons documentation table and points to the Signal release.
5. Continue maintaining the integration here. Track upstream version changes and test each new PhoneBox version before allowing it in the compatibility list.

Do not submit a placeholder listing. Do not describe a Community add-on entry as PhoneBox endorsement or bundled support.

### Stage E — Grow only where users pull us

After a stable history/reliability release, invite adapter contributions and consider additional data sources, exports and alerting based on actual user demand. Maintain a public issue template for source schema, units, privacy, install and test requirements. Keep the core small and avoid platform-specific collection code that belongs in a source project.

## 6. Release gates and measures of success

A release advertised as multi-device history must meet all of the following:

- persisted measurements are queryable after Relay restarts;
- replayed/rejected batches produce no duplicate history;
- a database failure never returns a success ACK;
- late samples stay in history without moving latest state backwards;
- missing/unsupported/unavailable values remain distinct from zero;
- tenant isolation covers ingest, history, fleet, publishing and export;
- finite retention and bounded queries have tests;
- two Relay instances use shared storage safely;
- a backup/restore and file-to-PostgreSQL migration have been exercised;
- PhoneBox integration is opt-in, loopback at the edge, least-privileged and removable;
- compatibility claims name exact PhoneBox versions that were actually tested;
- public distribution has a chosen licence and complete privacy disclosures.

Measure adoption through reproducible installs, active self-hosted deployments, useful bug reports and external adapters—not stars, flattering comments or an unsupported “official partnership” label.

## 7. Current baseline and open gaps

Already present on Signal's current main branch:

- PhoneBox 0.11.7 loopback reader with a strict version gate and a conservative allow-list of PC metrics (source-inspected, not live-certified);
- optional remote Node forwarding with per-node credentials and verified TLS;
- local single-host fleet publication to PhoneBox using a bounded, expiring pushed value;
- a declarative PhoneBox plugin that reads only `soptraz.signal.fleet`;
- a prior upstream design discussion and maintainer confirmation in PhoneBox issue #1993.

Not yet delivered or certified:

- shared transactional PostgreSQL ingest and multi-instance Relay;
- persistent observation history and a historical read API;
- finite retention enforcement and two-Relay production tests;
- tenant-scoped read-only credentials for PhoneBox history consumers;
- the per-host same-OS-user Signal companion and PhoneBox historical chart (the primary user-facing deliverable);
- a live-tested PhoneBox installation across the supported execution surfaces, including 0.11.8's local-peer account restriction;
- a public Signal licence and a tagged redistributable integration release;
- PhoneBox's Community add-ons table entry.

Track the backend foundation in [Signal issue #23](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/23), the PhoneBox-first local companion and history panel in [issue #31](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/31), the architecture decision in [ADR 0001](../adr/0001-relay-postgresql-multi-team.md), and the existing PhoneBox contract in [docs/PHONEBOX.md](../PHONEBOX.md).

## 8. Operational compatibility note — PhoneBox 0.11.8

PhoneBox Agent 0.11.8 is the latest release checked on 2026-12-19. Its release notes and upstream PR #2067 add local-peer checks on Windows and Linux, refusing loopback clients owned by another OS account. The Signal implementation remains pinned to 0.11.7 until 0.11.8 has been tested live; source review alone is not a compatibility test.

This has an architectural consequence, not just a version bump: the local reader and local history publisher must be a per-host companion running under PhoneBox Agent's account. The central Relay remains remote and TLS-authenticated. Never expose the PhoneBox local port, run a workaround as another user, proxy the Agent API to the network, or weaken the upstream local-peer protection.

References: [PhoneBox 0.11.8 release](https://github.com/ersinkoc/phonebox/releases/tag/v0.11.8), [upstream LocalPeer hardening PR #2067](https://github.com/ersinkoc/phonebox/pull/2067).

## 9. References

- [PhoneBox maintainer's answer in issue #1993](https://github.com/ersinkoc/phonebox/issues/1993#issuecomment-7840450007)
- [PhoneBox integration guide](https://github.com/ersinkoc/phonebox/blob/main/docs/INTEGRATION-GUIDE.md)
- [PhoneBox plugin API design](https://github.com/ersinkoc/phonebox/blob/main/docs/PLUGINS-DESIGN.md)
- [PhoneBox contribution and privacy rules](https://github.com/ersinkoc/phonebox/blob/main/CONTRIBUTING.md)
- [PhoneBox Community add-ons directory](https://github.com/ersinkoc/phonebox/blob/main/docs/COMMUNITY-ADDONS.md)
- [Signal PhoneBox integration contract](../PHONEBOX.md)
- [Signal M2.5 transactional history milestone](https://github.com/JavierGrecco/SOPTRAZ-Signal/issues/23)
