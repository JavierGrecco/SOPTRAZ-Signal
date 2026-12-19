# Integration contracts

## SOPTRAZ Field

SOPTRAZ Field is an **optional external enrichment source** for the PhoneBox-first Signal product. It contributes deeper, source-specific diagnostics when a technician requests them; it is not required for PhoneBox metric history, Relay ingestion or the PhoneBox widget.

### What exists today

The current `main` branch exposes one-shot commands such as:

- `pc-check --json`;
- `system-report`, `process-report`, `service-report`;
- `battery-report`, `thermal-report`, `device-errors-report`, `event-log-report`;
- specialized storage and network diagnostics.

These are diagnostic snapshots, not a continuous telemetry stream. Signal's first SOPTRAZ adapter imports an explicitly exported JSON report. It preserves source report identity/version and does not launch heavyweight diagnostics on a short polling loop.

### Live feed (implemented)

SOPTRAZ Field `main` now exposes read-only samples through:

```sh
soptraz telemetry watch --interval 10s --format ndjson
```

The versioned `soptraz.telemetry.v1` contract is implemented in [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151) and the Signal importer/stream consumer in [Signal PR #19](https://github.com/JavierGrecco/SOPTRAZ-Signal/pull/19); both are merged. The exporter reuses Field collectors and platform coverage semantics. Signal consumes the public NDJSON contract and does not duplicate platform-specific collection logic. See [SOPTRAZ telemetry runbook](SOPTRAZ_TELEMETRY.md) and [Node guide](NODE.md).

SOPTRAZ issue [#146 — guided baseline and before/after performance comparison](https://github.com/JavierGrecco/SOPTRAZ/issues/146) is related. The issue body describes activity modules that were not present in the reviewed `main` tree. Signal therefore depends only on published CLI/schema contracts and not on those internal module names. The separate telemetry export request [SOPTRAZ #149](https://github.com/JavierGrecco/SOPTRAZ/issues/149) was delivered through PR #151.

### Compatibility policy

- No import of SOPTRAZ internal Go packages from Signal.
- Exchange data only through versioned public JSON contracts or explicit CLI output.
- Pin supported schema versions and keep sanitized fixtures from real reports.
- Fail closed on unsupported schema versions and malformed/security-sensitive values.
- Preserve partial, unsupported, blocked and unknown source statuses.

## PhoneBox

### Upstream guidance and compatibility

The PhoneBox maintainer answered the integration design discussion in [PhoneBox #1993](https://github.com/ersinkoc/phonebox/issues/1993#issuecomment-7840450007):

- Reading `GET /api/state` from a companion on loopback and posting to `/api/push/{key}` on the local agent are established community add-on patterns.
- Extracting only `pc` and dropping the rest of the state frame is the right boundary.
- There is **no stable external contract** for `/api/state`; it is the panel's state frame and its shape can change.
- `GET /api/info` exposes the agent version so a companion can reject versions it has not tested.
- The push API is the stable surface for add-ons.
- A future Community add-on listing requires an installable public release and exact disclosures of data sent, Relay host, frequency, opt-out and tested PhoneBox versions.

The source-reviewed allow-list contains PhoneBox Agent **0.11.7 and 0.11.8**. Neither is live-certified: installed-Agent tests and sanitized fixtures are still pending. The seven PC fields Signal reads are unchanged in 0.11.8; its newly optional battery field is ignored by Signal. It requests `/api/info` first, extracts only `version`, and refuses every version not in its explicit allow-list before requesting `/api/state`. Other `/api/info` fields (including paths and device/ADB details) are ignored. Compatibility must be re-tested before adding a future version.

**Agent 0.11.8 local-peer security:** on Windows and Linux, loopback clients from a different OS account are refused. The future local input/output companion must therefore run as the same OS user as PhoneBox Agent. Do not configure a Relay service under another account to access the local Agent directly. macOS has different behaviour and needs separate live validation. Do not bypass the local-peer gate or expose the settings port to the network. See [PhoneBox 0.11.8 release](https://github.com/ersinkoc/phonebox/releases/tag/v0.11.8) and [upstream PR #2067](https://github.com/ersinkoc/phonebox/pull/2067).

### Local input

On a computer that runs PhoneBox Agent, Signal reads the local agent at `127.0.0.1` (default port 8765). PhoneBox can save a custom local port in its config; Signal deliberately does not read `config.json`, so the operator must pass the same value with `watch-phonebox --port`. Signal mirrors PhoneBox `AgentEndpoint.Valid`: 1024–65535, excluding the browser bad-port list (including 6000 and 10080). It extracts only:

- root `ts` (Unix milliseconds) as the state-frame timestamp. It is not a per-metric sampling timestamp; Signal records this limitation explicitly;
- `pc.cpu`, `pc.cpuTemp`;
- `pc.ramUsedGb`, `pc.ramTotalGb` (normalized as GiB; PhoneBox computes these using 1024³ bytes per unit);
- `pc.netDownBps`, `pc.netUpBps`;
- `pc.uptimeSec`.

PhoneBox's `SystemMonitor` samples on its one-second loop. `ramUsedGb` and `ramTotalGb` are calculated from native memory readings using 1024³ bytes per GiB and rounded to 0.1 GiB; `netDownBps` and `netUpBps` are bytes per second. Its `NetworkRateSampler` reports zero until it has two successful counter reads, then keeps the last good rate when a read fails; the state API has no independent freshness flag. The root `ts` dates the serialized state frame, not the exact sampling instant of every metric. Signal records these limitations rather than treating the values as synchronized, fresh or independently corroborating evidence. No other state fields are retained or forwarded. The adapter applies response-size and timeout limits, disables proxy use, refuses redirects and dials only the configured loopback address. This initial mapping intentionally omits disk labels, GPU names, host name, media, rules, events and privacy state.

### Authentication boundary

- `/api/state` is available to paired phones over LAN only with the PhoneBox phone key. The webhook key does **not** authorize that read.
- Signal does not request, read or store the PhoneBox phone key, webhook key or `config.json`.
- A Signal Node reads its co-located agent through loopback, not through the remote PhoneBox LAN API.
- Remote Signal Nodes authenticate only to the Signal Relay using unique per-node credentials over TLS.
- The Relay sends its aggregate to a PhoneBox agent on the same host through loopback. A local sender does not need the webhook key.
- Remote Nodes never call PhoneBox webhooks and never receive the global PhoneBox webhook key.

### Output and plugin boundary

The current one-shot output can publish a PhoneBox-only latest summary or add an explicitly supplied SOPTRAZ report as optional context. The future PhoneBox-facing history output should be a per-host local companion that publishes a bounded history/fleet summary to `POST /api/push/soptraz.signal.fleet` on the local Agent. On Windows/Linux Agent 0.11.8+, this companion must run under the same OS account as Agent; a differently privileged Relay service must not push directly. The declarative widget declares only:

```json
{
  "reads": {
    "state": [],
    "push": ["soptraz.signal.fleet"]
  }
}
```

PhoneBox declarative plugins cannot make HTTP requests, run executables or load sidecars. Signal performs all collection and network I/O; the widget is a presentation-only surface and receives no credentials or raw diagnostic bundles.

### Compatibility tests

Before supporting any new PhoneBox Agent version:

- pin the exact `/api/info.version` value;
- capture sanitized `/api/state` fixtures from that exact version;
- verify timestamp, metric field names, nullability and units;
- verify only allow-listed `pc` fields become Signal observations;
- test unsupported versions, malformed/oversized responses and redirects;
- verify push payload size and plugin rendering against the minimum supported PhoneBox release.

## Source overlap and numeric comparability

PhoneBox and SOPTRAZ may read the same operating-system counters through different code paths. The PhoneBox adapter and the `pc-check` importer both currently set `independenceGroup: "unknown"` and `coverage: "partial"`. Different product names do not constitute independent evidence.

Although the current field mappings identify PhoneBox RAM as `memory.used` in GiB and SOPTRAZ RAM as `system.memory.used_bytes` in bytes, that alone does not authorize numeric cross-source diagnosis. PhoneBox samples a live native memory reading on its one-second monitor loop and rounds it to 0.1 GiB. SOPTRAZ `pc-check` is a one-shot report assembled from separate collectors; its top-level `generated_at` is report time, not the precise sample time of the memory collector. The two repositories also use different OS collection paths. Until we validate equivalence and timing per OS with real sanitized captures, Signal must not label equal or different RAM values as corroborated or conflicting evidence. The current Node PR therefore contains no correlation engine. A future comparison rule needs a reviewed semantic contract, source-aligned fixtures and explicit per-platform validation.
