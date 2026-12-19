# Relay Node batch protocol

Status: **implemented HTTPS ingress and optional Node sender; multi-node deployment certification remains pending**.

This document defines the Node-to-Relay payload boundary. A TLS-only HTTP ingest handler, `signal relay serve` command and optional verified-HTTPS Node sender now exist on the Relay work branch; live multi-node deployment validation remains pending.

## Request target

The ingress route is:

`POST /v1/nodes/{deviceId}/observations`

The request uses a per-node bearer credential in the `Authorization` header over a verified TLS connection. Credentials must never appear in a URL, body, log line or PhoneBox configuration. The path identity, envelope `deviceId` and every observation's `asset.deviceId` must match exactly.

The TLS-only HTTP route and authentication middleware are implemented on the Relay work branch. They verify the bearer token, bind its device ID to the URL path and batch envelope, apply bounded rate/concurrency/body limits, and persist the combined state before acknowledging. Credential enrollment/rotation/revocation remains local CLI only; no remote admin endpoint exists. The serving process holds the exclusive credential-store lock, so operators must stop it before local credential administration and restart it to load changes.

## Envelope: `signal.node-batch.v1`

```json
{
  "schemaVersion": "signal.node-batch.v1",
  "deviceId": "device-01",
  "sessionId": "0123456789abcdefghijklmnopqrstuv",
  "sequence": 1,
  "sentAt": "2026-12-18T12:00:00Z",
  "observations": [
    {
      "schemaVersion": "signal.observation.v1",
      "id": "obs-01",
      "asset": {
        "deviceId": "device-01",
        "platform": "linux",
        "architecture": "amd64"
      },
      "producer": {
        "product": "phonebox",
        "component": "PhoneBox Agent",
        "version": "0.11.7",
        "adapterId": "phonebox-local",
        "adapterVersion": "0.1.0",
        "collectorFamily": "phonebox-system-monitor",
        "measurementPath": "local-api",
        "independenceGroup": "phonebox-system-monitor"
      },
      "metric": {
        "name": "cpu.utilization",
        "value": 42,
        "unit": "percent",
        "scope": "host",
        "availability": "available"
      },
      "observedAt": "2026-12-18T11:59:55Z",
      "collectedAt": "2026-12-18T11:59:57Z",
      "sampleCount": 1,
      "coverage": "complete"
    }
  ]
}
```

The example is illustrative and its timestamps are historical; an actual sender must supply its current send time and original observation timestamps.

## Validation limits

| Field / rule | Limit |
|---|---:|
| Encoded request body | 1 MiB maximum |
| Observations per batch | 1–256 |
| Devices in the initial fleet contract | 500 maximum |
| `deviceId` | 1–128 bytes, non-blank |
| `sessionId` | 22–64 URL-safe characters |
| `sequence` | Positive integer |
| `sentAt` freshness | No more than 5 minutes old |
| Future clock skew | 30 seconds |
| Observation IDs | Unique inside one batch |

The decoder rejects unknown JSON fields, multiple JSON values, null/empty observation arrays, invalid observations, duplicate observation IDs, and any observation whose asset identity differs from the batch identity. Observation timestamps more than 30 seconds after `sentAt` are rejected. `DecodeNodeBatch` does not use a wall clock: an ingress must call `ValidateFreshness(now)` after decoding and before changing replay or fleet state. `MemoryReplayGuard.Accept` performs both checks for development/tests.

The protocol preserves each observation's `observedAt` and `collectedAt`. A fresh transport envelope does not make an old measurement fresh. Relay aggregation must retain per-metric timestamps and must not replace missing or stale values with zero.

## Sessions and replay ordering

A Node creates a cryptographically random session ID (at least 128 bits of entropy), starts that session at sequence 1, and increments the sequence for each later batch. A process restart creates a new session and restarts the sequence at 1.

For each device, the Relay accepts:
- a strictly increasing sequence in the current session; or
- sequence 1 in a new session, only when `sentAt` is later than the last accepted batch.

Batches outside the freshness window are rejected before state is changed. The package includes a bounded process-local guard for tests and a file-backed snapshot guard. The file-backed guard serializes one writer with an exclusive `.lock` file, stores at most 500 device positions, writes a same-directory temporary snapshot, syncs it and replaces the previous snapshot before accepting the in-memory position. It reloads sequence/session positions after a normal process restart. On Unix it rejects group/world-writable state directories and tightens the state file to mode 0600; on Windows, the operator must secure the directory with filesystem ACLs because `os.FileMode` does not represent the full ACL. An unclean shutdown can leave a stale lock; the lock must not be deleted until an operator verifies that no Relay process is active.

The file guard is single-process only, does not provide multi-host coordination or database-grade transaction semantics, and is not yet wired into a Relay service. It is a durable local checkpoint for development/early deployment validation, not approval to expose an unauthenticated network listener. A production Relay must use a reviewed durable atomic replay store (for example a transactional database) before acknowledging authenticated batches.

## Implemented versus pending

Implemented in `internal/relay`:
- strict `signal.node-batch.v1` decoder and semantic validator;
- request and observation-count limits;
- per-device identity binding and duplicate-ID rejection;
- transport freshness validation;
- bounded in-memory replay-ordering primitive for tests;
- single-process file-backed replay checkpoint with an exclusive lock and restart-recovery tests;
- file-backed Node credential lifecycle with one-time 256-bit tokens, SHA-256 verifiers, rotation/revocation and constant-time authentication checks;
- the TLS ingest handler, which binds the verified credential identity to the URL path, batch envelope and each observation identity before state mutation.

Implemented in `internal/relay` (additional state-store work):
- combined single-process `signal.relay-state.v1` snapshot containing session/sequence replay position, relay receive time and up to 256 latest observations per device;
- atomic persistence of replay position and merged observations in the same bounded file snapshot;
- rejects duplicate metric identities in one incoming batch and preserves the newer measurement when a later batch carries an older sample;
- defensive sorted snapshots, restart recovery, exclusive process lock and bounded state size (64 MiB);
- read-only fleet-summary projection with deterministic node ordering and explicit online/stale/offline/unknown status derived from Relay `LastSeen` (defaults: 90 seconds stale threshold, 5 minutes offline threshold);
- preservation of metric scalar values, availability and original `observedAt`; active enrolled devices with no Relay state map to `unknown`/null `LastSeen` and empty metric arrays; revoked credentials are omitted; ambiguous duplicate metric names fail closed rather than being silently combined;

The TLS ingest handler uses this combined snapshot through `FileRelayStateStore.Accept`, so the replay position and latest observation set are committed together before a success acknowledgement. It remains a one-process file store; do not wire separate `FileReplayGuard` state into ingress and assume that would be atomic with the observations.

Implemented in `cmd/signal` and `internal/adapters/phonebox`:
- opt-in periodic publishing of the current derived summary to a PhoneBox Agent bound to Relay-host loopback only, using the fixed `soptraz.signal.fleet` key and a 90-second TTL. It is disabled by default and constrained to a 10-second-to-1-minute interval (30 seconds default); a failed push is logged and the next interval retries only the latest snapshot.

Still required before production or multi-node deployment:
- live deployment validation with Nodes on separate physical hosts, including real DNS/network/firewall paths and certificate trust distribution (the local two-Node TLS integration test is not a substitute);
- a protected remote administrative workflow; local CLI enrollment/rotation/revocation and one-time token handoff exist, but HTTP/admin endpoints do not;
- production-grade transactional replay storage for authenticated ingress and multi-instance deployments;
- production-grade durable multi-instance credential/replay/latest-state backend; the current single-process fleet inventory is derived from active credential records and Relay state;
- a persistent Node-side offline queue and delivery across process restarts (the initial sender retries briefly and reattempts on the next polling cycle only);
- structured redacted audit logging, service packaging, backup/restore and incident-response procedures;
- full security review and live multi-machine deployment validation.

Do not treat the current file-backed implementation as a production/multi-instance Relay. It includes authentication, TLS and bounded rate limiting, but its local credential/state files are single-process checkpoints, not a transactional production backend. No PhoneBox webhook key or remote command interface is implemented here. The optional local fleet push sends only the allow-listed `signal.fleet.v1` summary to the fixed PhoneBox push key; it does not expose a fleet HTTP read endpoint.
