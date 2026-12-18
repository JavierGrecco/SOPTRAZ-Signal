# Relay Node batch protocol

Status: **implemented transport contract; no network ingress is enabled yet**.

This document fixes the first Node-to-Relay payload boundary before exposing a network listener. A local per-node credential lifecycle primitive now exists, but there is still no Relay server, TLS listener, network authentication middleware or Node sender.

## Request target

The planned ingress is:

`POST /v1/nodes/{deviceId}/observations`

The request will use a per-node bearer credential in the `Authorization` header over a TLS connection. Credentials must never appear in a URL, body, log line or PhoneBox configuration. The path identity, envelope `deviceId` and every observation's `asset.deviceId` must match exactly.

The HTTP endpoint and authentication middleware are not implemented. The credential registry can enroll, rotate, revoke and verify tokens locally, and the administrative CLI exposes those local operations. No network route or remote administration endpoint exists.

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
- the local credential registry, which verifies per-node bearer tokens; URL/path/envelope identity binding is pending in the HTTP handler.

Implemented in `internal/relay` (additional state-store work):
- combined single-process `signal.relay-state.v1` snapshot containing session/sequence replay position, relay receive time and up to 256 latest observations per device;
- atomic persistence of replay position and merged observations in the same bounded file snapshot;
- rejects duplicate metric identities in one incoming batch and preserves the newer measurement when a later batch carries an older sample;
- defensive sorted snapshots, restart recovery, exclusive process lock and bounded state size (64 MiB).

The combined snapshot supersedes separate replay-position handling for any future handler that uses `FileRelayStateStore.Accept`. It remains a one-process file store; do not wire separate `FileReplayGuard` state into ingress and assume that would be atomic with the observations.

Still required before any network deployment:
- TLS listener and certificate lifecycle;
- TLS listener and HTTP authentication middleware that verifies the token and binds its device ID to both URL and batch identities after bounded body decoding;
- a protected remote administrative workflow; local CLI enrollment/rotation/revocation and one-time token handoff exist, but HTTP/admin endpoints do not;
- production-grade transactional replay storage for authenticated ingress and multi-instance deployments;
- per-node rate limits and concurrency bounds;
- multi-instance transactional storage and offline/stale derivation;
- structured redacted audit logging, service configuration and operational runbooks;
- full security review and live multi-node end-to-end tests.

Do not expose this package as a running Relay or place it on an untrusted network. The file guard is not a replacement for authentication, TLS, rate limiting or reviewed production storage. No Node credential, PhoneBox webhook key or remote command interface is implemented here.
