# Contract audit: PhoneBox Agent and SOPTRAZ Field

**Audit date:** 2026-12-18  
**Purpose:** record which upstream contracts Signal actually consumes and which assumptions remain unverified. This document is not a compatibility certification.

## PhoneBox Agent

Reviewed upstream source:

- `agent/PhoneBox.Agent/PhoneBox.Agent.csproj`: current project version is `0.11.7`.
- `agent/PhoneBox.Agent/AgentEndpoint.cs`: installed local endpoint defaults to `127.0.0.1:8765`; a saved port can override it. `AgentEndpoint.Valid` accepts 1024–65535 except the browser bad-port list.
- `agent/PhoneBox.Agent/SystemMonitor.cs`: the monitor samples the computer on a one-second loop and publishes a `PcSnapshot`.
- `agent/PhoneBox.Agent/NetworkRateSampler.cs`: network rates are derived from byte counters.

Signal's adapter follows this boundary:

1. Request `GET /api/info` first and retain only the `version`.
2. Refuse to request `GET /api/state` unless the version is explicitly allow-listed. The initial allow-list contains only `0.11.7`.
3. Read only the state frame's root `ts` and the allow-listed scalar fields under `pc`. Ignore all other state and info fields.
4. Connect only to `127.0.0.1`, disable proxies, refuse redirects, set request timeouts and cap response bodies.

The seven current mappings are:

| PhoneBox `pc` field | Signal metric | Signal unit | Source semantics |
|---|---|---|---|
| `cpu` | `cpu.utilization` | `percent` | Nullable; missing remains unknown |
| `cpuTemp` | `cpu.temperature` | `celsius` | Nullable; missing remains unknown |
| `ramUsedGb` | `memory.used` | `GiB` | PhoneBox divides native bytes by 1024³ and rounds to 0.1 GiB |
| `ramTotalGb` | `memory.total` | `GiB` | Same conversion and rounding |
| `netDownBps` | `network.download` | `bytes/second` | Byte rate, not bits/second |
| `netUpBps` | `network.upload` | `bytes/second` | Byte rate, not bits/second |
| `uptimeSec` | `system.uptime` | `seconds` | Seconds |

**Time semantics:** `ts` is the root state-frame timestamp. It is not a precise timestamp for every CPU, memory or network measurement. Signal preserves it as the frame timestamp and attaches a limitation; it does not invent per-metric sample times.

**Network freshness:** PhoneBox's rate sampler starts at zero until it has two successful counter samples. When a counter read fails, it retains the last good rate. The public state frame does not expose a per-rate freshness flag. Zero therefore cannot always be interpreted as a newly sampled zero-traffic reading.

**Port semantics:** PhoneBox reads the installed local port from its settings (8765 by default). Signal does not read PhoneBox `config.json`; an operator who changed the port must pass the same value using `watch-phonebox --port`. Signal mirrors PhoneBox's port validity rule, including browser-blocked ports.

**Compatibility status:** source-inspected for version 0.11.7 only. A live run against an installed PhoneBox 0.11.7 agent and a sanitized fixture captured from that run are still release gates. The maintainer explicitly states that `/api/state` is a panel frame, not a stable external schema; the version gate must remain.

## SOPTRAZ Field

Reviewed upstream source:

- `internal/modules/pccheck/assessment.go`: `SchemaVersion = "1.4.0"`, including top-level read-only and active-network-test flags.
- `internal/modules/fieldinventory/report.go`: `MemoryInfo` uses `available`, `total_bytes`, `available_bytes`, `used_bytes` and `used_percent`.
- `internal/modules/fieldinventory/report.go`: `UsedBytes` comes from the platform collector's virtual-memory snapshot. The field is `omitempty`; omission is not a numeric zero.
- `docs/product/field-pc-check.md`: `pc-check --json` is a bounded first-pass diagnostic report, not a continuous telemetry stream.

Signal's importer:

- Pins the input schema to `1.4.0` and caps the report at 1 MiB.
- Requires a device ID, report timestamp, status, host platform/architecture, and explicit `mutations_applied: false` and `active_network_tests: false`.
- Maps `memory.used_bytes` to `system.memory.used_bytes` with unit `bytes`; `memory.used_percent` maps to `system.memory.used_percent` with unit `percent`.
- Preserves missing or unavailable memory values as JSON `null` with `unknown` availability. It does not convert an omitted `omitempty` field into zero.
- Drops unapproved identifiers, paths, detailed event text, device names and free-text evidence.
- Marks imported observations `coverage: partial` and `independenceGroup: unknown`.

**Time semantics:** `generated_at` is the report's timestamp, not a separate timestamp for the memory collector or every other subsystem. Signal carries that report-level limitation on every imported observation.

**Execution semantics:** the importer reads a report explicitly supplied by the operator or a pipe. It does not launch SOPTRAZ and does not schedule or repeatedly run `pc-check`. A one-shot diagnostic must not be used as a five- or ten-second telemetry poller.

## What the current contracts do not justify

The field names and units can be mapped without loss of unit meaning, but that does not prove that PhoneBox and SOPTRAZ RAM-used values are numerically interchangeable:

- PhoneBox reads native OS memory through its own platform-specific implementation, samples every second and rounds the displayed GiB value to one decimal place.
- SOPTRAZ uses gopsutil's virtual-memory report as part of a one-shot multi-collector diagnostic; its timestamp is at report level.
- The two projects have not yet established equivalent per-OS definitions for the exact memory-used value or an aligned measurement window.
- Both current adapters explicitly report partial coverage and unknown measurement independence.

Accordingly, the current Node milestone does **not** include a cross-source numeric correlation rule. We must not call matching values corroborated or differing values conflicting until semantic equivalence and time alignment have been validated per OS using real sanitized captures. Different product names alone do not establish independent evidence.

## Test evidence and remaining certification

Current repository tests use bounded, source-shaped synthetic JSON fixtures. They verify field names, units, version rejection, nullability, privacy filtering, timestamp handling, unsupported ports and failure handling. These tests validate Signal's adapter behavior against the reviewed contract shape; they do not prove compatibility with a running upstream binary.

Still required before advertising compatibility:

1. Run Signal against an installed PhoneBox Agent 0.11.7 on Windows, Linux and macOS as applicable; retain sanitized captured fixtures.
2. Capture a sanitized real SOPTRAZ `pc-check --json` 1.4.0 report and verify the importer against it.
3. Define and validate per-platform memory semantics and aligned timestamps before implementing any numeric cross-source comparison.
4. Revisit the PhoneBox version allow-list only after repeating the live checks for each new version.

The Node-only PR is kept separate from correlation experiments so its cross-platform build and tests remain reviewable.
