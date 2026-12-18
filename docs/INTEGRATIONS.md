# Integration contracts

## SOPTRAZ Field

### What exists today

The current `main` branch exposes one-shot commands such as:

- `pc-check --json`;
- `system-report`, `process-report`, `service-report`;
- `battery-report`, `thermal-report`, `device-errors-report`, `event-log-report`;
- specialized storage and network diagnostics.

These are diagnostic snapshots, not a continuous telemetry stream. Signal's first SOPTRAZ adapter is therefore a bounded import path for an exported JSON report. It will preserve the source report ID/version and will not launch heavy diagnostics on a short polling loop.

### Future live feed

A future SOPTRAZ output contract may expose read-only samples, for example:

```sh
soptraz telemetry watch --interval 10s --format ndjson
```

This is a **proposed interface, not an existing command**. Its implementation belongs in SOPTRAZ Field, reusing the Field collectors and their coverage semantics. Signal should consume its NDJSON contract and must not duplicate the platform-specific collection logic.

SOPTRAZ issue [#146 — guided baseline and before/after performance comparison](https://github.com/JavierGrecco/SOPTRAZ/issues/146) is related. Before building on any proposed activity modules, verify that they are actually present in the target release/branch and agree a stable external contract with the SOPTRAZ maintainers.

### Compatibility policy

- No import of SOPTRAZ internal Go packages from Signal.
- Exchange data only through versioned public JSON contracts or explicit CLI output.
- Pin supported schema versions and keep fixtures from real, sanitized reports.
- Unknown fields may be ignored only when the contract explicitly marks them optional; security-sensitive unknown fields fail closed.
- Preserve partial, unsupported, blocked and unknown source statuses.

## PhoneBox

### Supported direction

PhoneBox offers two useful, distinct surfaces:

1. Its local agent state, `GET /api/state`, includes a `pc` snapshot built by `SystemMonitor.Read()`. Signal may read this from the local loopback endpoint on the same computer, behind a versioned compatibility adapter.
2. Its webhook API accepts `POST /api/push/{key}` and `POST /api/notify`. A sender on the same computer can use the local endpoint without a key; remote senders use the webhook key.

The local-state adapter extracts only `pc`. The PhoneBox state envelope also contains other fields (host, events, rules, media, privacy, etc.); Signal must not persist or forward those fields.

### Authentication boundary

- PhoneBox documents `/api/state` as part of the panel state API. Its LAN allow-list includes the path for paired phones, but access over Wi-Fi uses the paired phone key. The webhook key does **not** authorize `/api/state`.
- Signal does not receive or store a PhoneBox phone key. It reads the local agent through loopback on the same host.
- A remote Signal Node authenticates only to Signal Relay with its own per-node credential.
- The Relay sends the aggregate to PhoneBox through loopback on the Relay host. It does not distribute the PhoneBox webhook key.

### Plugin boundary

PhoneBox declarative plugins in the current plugin design cannot make HTTP requests, run executables or load sidecars. The Signal companion performs all collection and network I/O. The plugin is a small, read-only renderer with an exact `reads.push` declaration, initially:

```json
{
  "reads": {
    "state": [],
    "push": ["soptraz.signal.fleet"]
  }
}
```

The plugin must never receive node credentials, PhoneBox keys, diagnostic raw reports, process arguments, paths or environment variables.

### Compatibility and tests

Before each supported release:

- verify local loopback binding and `/api/state` response shape;
- verify `pc` field names, units, nullability and timestamp semantics;
- test that only allow-listed `pc` fields enter Signal;
- test that a webhook key is never used as a read credential;
- verify push size, key syntax and widget rendering against the declared PhoneBox minimum version.

## Source overlap

PhoneBox and SOPTRAZ may read the same operating-system counters through different code paths. Signal must map the underlying measurement path before assigning independent evidence groups. If it cannot determine the measurement substrate, it uses `independenceGroup: "unknown"` and does not claim independent corroboration.
