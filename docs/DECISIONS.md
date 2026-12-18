# Architecture decisions

## ADR-0001 — Keep Signal independent from SOPTRAZ Field and PhoneBox

**Status:** Accepted

Signal is a separate repository and runtime boundary. It exchanges versioned public data contracts with SOPTRAZ Field and integrates with PhoneBox through a companion adapter. It does not import SOPTRAZ internals or copy PhoneBox source.

**Reasoning:** separate release cycles, optional deployment, clear ownership and reduced coupling.

## ADR-0002 — Do not fork PhoneBox for the first integration

**Status:** Accepted

The first PhoneBox integration uses the local agent state read path and webhook push path, plus a declarative widget that reads a declared pushed key. Signal owns the network companion.

**Reasoning:** current PhoneBox interfaces are sufficient for the planned read-only local source and push-only presentation path. A fork would add upstream merge and release maintenance without a demonstrated requirement.

## ADR-0003 — Corroboration requires proven measurement independence

**Status:** Accepted

Different product names or processes do not constitute independent measurements. Signal groups observations by their underlying collection path. Unknown independence cannot produce a corroborated status.

**Reasoning:** prevent false confidence caused by two adapters reading the same OS counter.

## ADR-0004 — No heavy diagnostic polling

**Status:** Accepted

One-shot diagnostics and specialist reports are imported as explicit evidence. They are not invoked on the live telemetry interval. Continuous samples must come from a dedicated, bounded export contract in the source project.

**Reasoning:** avoid duplicated collection, unnecessary load and misleading comparisons between snapshots and continuous samples.
