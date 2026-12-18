# SOPTRAZ Signal

**Telemetry, evidence correlation and integration for technical operations.**

SOPTRAZ Signal is an independent companion layer designed to connect data producers and user-facing tools without coupling them to one another. It will normalize observations from SOPTRAZ Field and supported local PhoneBox agents, correlate them with explicit provenance, and publish concise findings to dashboards such as PhoneBox.

> **Project status:** architecture and contract bootstrap. The repository is being initialized. No production collector, relay, PhoneBox plugin, or live SOPTRAZ telemetry stream is claimed as available yet.

## Why Signal exists

SOPTRAZ Field is the technical diagnostic and evidence authority. PhoneBox is an optional observation surface and dashboard. Signal sits between them:

- **Ingest:** accept bounded, versioned observations and diagnostic evidence from supported sources.
- **Normalize:** preserve units, scope, timestamps, coverage, source identity and collection method.
- **Correlate:** compare only measurements that are semantically and temporally comparable; identify agreement, complementary evidence, gaps and conflicts.
- **Deliver:** publish an allow-listed fleet summary to PhoneBox or another future presentation adapter.

Signal is not a replacement for either project. It must remain useful when PhoneBox is not installed.

## Ecosystem

| Project | Owns | Does not own |
|---|---|---|
| [SOPTRAZ Field](https://github.com/JavierGrecco/SOPTRAZ) | Native diagnostics, technical reports, evidence, intervention context and verification | PhoneBox-specific presentation or relay credentials |
| **SOPTRAZ Signal** | Source adapters, transport, provenance, correlation, fleet aggregation and output adapters | Replacing diagnostic engines or claiming causality without evidence |
| [PhoneBox](https://github.com/ersinkoc/phonebox) | Its own readers/monitors, panel, widgets, notifications and local agent | SOPTRAZ diagnostic authority or Signal's evidence model |

## First integration design

```text
Each computer
  SOPTRAZ Field reports ───────┐
                               ├── Signal Node ──TLS + per-node credential──┐
  PhoneBox local /api/state ───┘                                            │
                                                                            ▼
                                                              Signal Relay / Fleet State
                                                                            │
                                                     local POST /api/push/<key>
                                                                            ▼
                                                              PhoneBox on relay host
                                                                            │
                                                           declarative Signal widget
                                                                            ▼
                                                                    Phone / Panel
```

Important boundaries:

- PhoneBox `GET /api/state` is read locally on the same computer by an optional adapter. It is not treated as a remote fleet API. Signal allow-lists the `pc` portion only and discards the rest of the response.
- Remote Signal Nodes authenticate to the Signal Relay with individual device credentials over TLS. They never receive the PhoneBox webhook key.
- The Relay sends the aggregate to the PhoneBox agent on loopback. PhoneBox's webhook key is not needed for a local sender.
- PhoneBox declarative plugins have no network access or sidecar execution. Signal performs I/O; the plugin only renders a declared pushed value.
- A PhoneBox-derived metric and a SOPTRAZ-derived metric are not automatically independent evidence. Correlation rules must account for shared underlying OS APIs and collector families.

See [Architecture](docs/ARCHITECTURE.md), [Integrations](docs/INTEGRATIONS.md), [Correlation model](docs/CORRELATION.md), [Security](docs/SECURITY.md), and [PhoneBox integration](docs/PHONEBOX.md).

## Current implementation

The first commit establishes the data contract and a strict observation validator. It does **not** yet implement:

- continuous telemetry collection in SOPTRAZ Field;
- a supported PhoneBox telemetry export API;
- Signal Node or Relay network services;
- cross-host history, alerting or automatic remediation;
- a production PhoneBox widget or plugin package.

The current SOPTRAZ CLI exposes one-shot diagnostic commands such as `pc-check --json` and specialized reports. Signal will initially import bounded diagnostic snapshots; it will not run a full diagnostic every few seconds. A future streaming adapter should reuse a stable SOPTRAZ export contract rather than reimplement its collectors.

## Development

Requires Go 1.27.4 (aligned with the current SOPTRAZ toolchain).

```sh
go test ./...
go vet ./...
go run ./cmd/signal version
go run ./cmd/signal validate-observation examples/observation.phonebox.json
```

## Project principles

1. **Source truth stays with the source.** Signal preserves provenance and never silently rewrites a source result.
2. **Unknown is not healthy.** Missing, unsupported, blocked, stale and partial data remain distinct.
3. **Correlation is not causation.** Findings explain what supports them and what remains unproven.
4. **No false independence.** Two adapters reading the same underlying counter do not count as two independent confirmations.
5. **Least privilege.** Per-node credentials, loopback-only PhoneBox access, bounded payloads and no remote command execution.
6. **Optional by design.** SOPTRAZ Field works without Signal; Signal works without PhoneBox; PhoneBox remains an upstream dependency, not a fork.

## License

No license has been selected for this repository yet. Until a license is added, do not assume permission to redistribute or reuse its code.
