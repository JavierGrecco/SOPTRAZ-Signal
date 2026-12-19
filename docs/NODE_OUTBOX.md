# Durable Node outbox

Status: **implemented as an optional single-process local spool; not a historical queue or a production multi-instance store**.

## Purpose

A Node can keep its newest complete observation snapshot on disk while the Signal Relay is unavailable. This closes the process-restart loss window for the latest state without turning the first Relay release into a time-series platform.

Enable it explicitly with `--relay-outbox-file` when using either `watch-phonebox` or `watch-soptraz-telemetry`:

```sh
signal watch-phonebox \
  --device-id workstation-01 \
  --interval 30s \
  --relay-url https://relay.example.internal:8443 \
  --relay-token-file ./workstation-01.credential.json \
  --relay-ca-bundle ./relay-ca.pem \
  --relay-outbox-file ./state/workstation-01.outbox.json
```

For the live Field telemetry bridge:

```sh
set -o pipefail
soptraz telemetry watch --interval 10s --format ndjson |
  signal watch-soptraz-telemetry \
    --relay-url https://relay.example.internal:8443 \
    --relay-token-file ./workstation-01.credential.json \
    --relay-ca-bundle ./relay-ca.pem \
    --relay-outbox-file ./state/workstation-01.outbox.json \
    workstation-01 linux amd64
```

Without explicit Relay URL, token file and verified HTTPS configuration, no network transmission occurs. The outbox flag requires `--relay-url`; it cannot enable forwarding by itself.

## Delivery semantics

1. The Node validates the incoming observation snapshot and verifies that every observation belongs to the configured opaque `deviceId`.
2. Before a network send, it writes the complete snapshot to a private temporary file, syncs it, atomically replaces the outbox file and syncs the parent directory on Unix.
3. The sender posts that snapshot using the existing TLS, per-device bearer credential, sequence/replay handling and strict Relay acknowledgement validation.
4. The outbox is removed only after the sender validates a successful ACK. A network error or invalid ACK leaves the snapshot on disk.
5. On the next sample, a newer complete snapshot replaces the older pending snapshot and is attempted. The stream bridge continues emitting local NDJSON while Relay send errors are reported; if its input ends with a pending snapshot, it exits non-zero and reports the retained file.

This is **at-least-once latest-state delivery**, not exactly-once event delivery. If Relay commits a batch and its ACK is lost, a restart may submit the same observations in a new Node session. Relay's replay checks and timestamp-aware latest-state merge prevent an older measurement from replacing a newer one.

## Bounds and privacy

- One outbox is bound to one device ID; a second Node cannot open it with a different ID.
- Maximum 256 observations and 1 MiB encoded file size.
- A new snapshot coalesces the old one. The outbox is not a time-series log and does not retain every poll.
- The file contains validated observation data and an update timestamp. It never contains the bearer token, CA private key or Relay credentials.
- Unix files and lock files use mode `0600`; the parent directory must not be group/world-writable. On Windows, the operator must apply an ACL granting access only to the Node service identity and administrators.
- A process-exclusive lock prevents two Node processes from sharing one outbox file. A stale lock must not be removed until confirming that no process is active.
- Use a local disk path, not a network filesystem or a shared directory. The outbox is a Node-local durability aid, not a distributed database.

## Operational limits

The outbox preserves only the latest snapshot waiting for an ACK. It does not provide offline time-series history, replay of every sample, multi-Node shared storage, high availability, remote enrollment, or a transactional Relay backend. The Relay's five-minute transport freshness check still applies to the envelope; original metric timestamps are never rewritten to make old measurements look fresh.

For a controlled pilot, place one protected outbox file per Node, monitor non-zero stream exits and disk availability, and verify restart delivery with the target Relay. Production/multi-instance deployment still requires a transactional shared store, central enrollment and a separate security/operations review.
