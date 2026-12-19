# Relay deployment and rotation runbook

Status: **operator runbook for the current development-stage Relay**. The automated two-Node test is local and deterministic; it is not certification of a multi-machine deployment.

## Scope and deployment limits

The current Relay is suitable for controlled development and pilot validation only. Its credential registry and combined replay/observation state are single-process file stores. They do not provide multi-instance coordination, high availability, database-grade transactions or a production secret-management boundary. Do not run multiple Relay processes against the same files, put the files on a shared network filesystem, or expose this implementation as a production fleet service without a reviewed transactional backend and security review.

The Relay accepts authenticated Node observation batches only. It has no remote administration API, shell, command execution, or remote diagnostic trigger. Nodes send data to the Relay; they do not receive commands.

The bearer credential is sent over TLS. The current design does not implement mutual TLS. A private CA bundle is supported on Nodes; no certificate issuer, ACME client, automatic renewal or certificate hot-reload is included.

## 1. Provision the Relay certificate

Use the organization’s approved certificate authority or certificate automation process. Issue a server certificate with a Subject Alternative Name (SAN) matching the exact DNS name or IP address that Nodes will use in `--relay-url`. A DNS SAN is required for a DNS endpoint; an IP SAN is required when Nodes connect by IP. Do not rely on the legacy Common Name field.

Install the certificate chain and matching private key on the Relay host. The Relay checks that both paths are regular files (not symlinks) and that the pair matches. On Unix, the private key must not be accessible by group or others; mode `0600` is recommended. On Windows, use filesystem ACLs to grant access only to the Relay service identity and administrators.

Keep the credential registry, observation state, certificate and private key in operator-managed locations with restricted access. Use separate paths for `--credential-file` and `--state-file`; they are independent stores and each uses its own exclusive lock. On Unix, a private directory such as mode `0700` is appropriate. On Windows, apply restrictive ACLs to the directories and files.

The server reads its certificate and key at startup. Replacing the files does not reload the certificate in a running process; restart the Relay after a certificate change.

## 2. Enroll each Node

Credential administration is local to the Relay host. The serving process holds the credential registry's exclusive lock, so stop `relay serve` before enrolling, rotating, revoking or listing credentials.

For each Node, issue a distinct opaque device ID and a distinct credential. Redirect the one-time credential response directly into a protected file; do not copy it into tickets, chat, shell history, logs or source control.

Example for a Unix Relay host:

```sh
umask 077
signal relay credential enroll \
  --state-file /var/lib/signal-relay/credentials.json \
  --device-id workstation-01 > workstation-01.credential.json
```

Repeat the command with the next device ID for every Node while the Relay remains stopped. The enrollment response contains the device ID, generation and bearer credential. The plaintext token is shown once; the store persists only its SHA-256 verifier. The file is a bearer secret and must be transferred to that Node through an approved protected channel.

Before distributing the file, check its permissions:

```sh
chmod 600 workstation-01.credential.json
```

On Windows, protect the file with an ACL that grants read access only to the Signal Node service identity and administrators. The token loader rejects symlinks, non-regular files and (on Unix) group/world-accessible token files. The credential JSON's `deviceId` must exactly match the Node's configured `--device-id`.

Start or restart the Relay after all local credential operations are complete. Do not try to run the credential CLI while the service is active; the exclusive lock is intentional.

## 3. Start the Relay

The default listener is `127.0.0.1:8443`, which is loopback-only. For remote Nodes, select a deliberate bind address and explicitly opt in to the non-loopback listener:

```sh
signal relay serve \
  --listen 0.0.0.0:8443 \
  --allow-remote \
  --credential-file /var/lib/signal-relay/credentials.json \
  --state-file /var/lib/signal-relay/relay-state.json \
  --tls-cert /etc/signal-relay/tls/relay-chain.pem \
  --tls-key /etc/signal-relay/tls/relay-key.pem
```

Bind only as broadly as the network design requires. Restrict the host firewall to the approved Node network or overlay and the Relay port. Prefer a private network overlay where appropriate, but keep TLS certificate validation enabled. Do not expose the listener to the public internet merely because authentication and TLS are present.

The Relay enforces TLS 1.2 or newer, bounded request/body/header sizes, read/write/idle timeouts, a concurrency cap and a per-device request-rate limit. The endpoint accepts only `POST /v1/nodes/{deviceId}/observations`.

A stale `.lock` file may remain after an unclean shutdown. Never remove one just because startup reports a lock conflict. First verify that no Relay process is still active and that the lock belongs to the stopped process; only then may an operator remove the stale lock file.

## 4. Configure each Node

For a certificate signed by a private CA, deliver the CA certificate bundle to the Node over the approved trust-distribution channel. The Node client combines system roots with the explicit PEM bundle and verifies both the chain and endpoint hostname. Do not disable verification or use a plain-HTTP endpoint.

Example:

```sh
signal watch-phonebox \
  --device-id workstation-01 \
  --interval 30s \
  --relay-url https://relay.example.internal:8443 \
  --relay-token-file ./workstation-01.credential.json \
  --relay-ca-bundle ./relay-ca.pem
```

For a publicly trusted server certificate, omit `--relay-ca-bundle`. The Relay URL must be an HTTPS origin without a path, query or embedded credentials. The Node token is sent only in the Authorization header. Redirects and environment/system HTTP proxies are disabled.

Remote forwarding remains disabled unless both `--relay-url` and `--relay-token-file` are supplied. The local NDJSON frame is written before forwarding. Without an outbox, continuous mode retries transient failures briefly and then tries the current snapshot at the next poll. The Signal durable-outbox work branch adds optional `--relay-outbox-file <private-path>`: each complete observation batch is persisted locally before delivery, queued in FIFO order and removed only after a valid Relay ACK. The queue survives normal Node restarts and provides at-least-once delivery, not exactly-once delivery.

The outbox is local to one device and one Signal process. It is bounded to 1,024 batches / 32 MiB (1 MiB per batch), uses a private file and exclusive process lock, refuses new entries when full, and must not be shared across hosts or devices. The Node should use a dedicated queue path such as `./state/workstation-01.outbox.json` with restrictive directory permissions. The outbox does not make the Relay's credential or replay/observation stores transactional, does not provide Relay high availability, and does not create organization/tenant isolation. Old observations retain their original timestamps when replayed; downstream views must evaluate metric timestamps separately from Relay last-seen time.

### SOPTRAZ Field telemetry v1 (separate one-shot import)

The low-impact Field exporter and its Signal importer are proposed in [SOPTRAZ PR #151](https://github.com/JavierGrecco/SOPTRAZ/pull/151) and [Signal PR #19](https://github.com/JavierGrecco/SOPTRAZ-Signal/pull/19). Both PRs are still open and unmerged. These commands therefore require builds from the matching development branches; they are not present in released stable binaries yet.

On the computer being measured, create a single snapshot and pipe it to Signal. The Signal command runs locally as the Node and sends only when the Relay options and this device's credential are supplied:

```sh
soptraz telemetry snapshot --json | signal import-soptraz-telemetry \
  --relay-url https://relay.example.internal:8443 \
  --relay-token-file ./workstation-01.credential.json \
  --relay-ca-bundle ./relay-ca.pem \
  - workstation-01 linux amd64
```

Omit `--relay-ca-bundle` when the server certificate chains to a root already trusted by the Node. The ID, platform and architecture at the end must describe the source computer. The device ID must already be enrolled at the Relay and the token file must contain that device's matching credential. The importer does not infer host identity and never uses PhoneBox keys.

For a finite sampling window, first record the Field watch output to a file, stop it with Ctrl+C, then import the completed file:

```sh
soptraz telemetry watch --interval 10s --format ndjson > telemetry.ndjson
# after stopping the watch:
signal import-soptraz-telemetry --ndjson \
  --relay-url https://relay.example.internal:8443 \
  --relay-token-file ./workstation-01.credential.json \
  --relay-ca-bundle ./relay-ca.pem \
  telemetry.ndjson workstation-01 linux amd64
```

The watch command itself writes NDJSON to stdout; shell redirection creates the file. Signal imports a finite stream, not a live tail. It validates the complete input (maximum 2 MiB and 256 snapshots) and preserves each snapshot in local output. Because Relay is a latest-state store, it forwards only the final complete snapshot, and only when every metric is no more than 5 minutes old or 30 seconds in the future. When the final snapshot is stale or future-dated, local output is still emitted, Relay forwarding is skipped and the importer exits non-zero. There is no historical time-series storage or durable offline queue in this path.

For continuous operation on the measured computer, use a live pipe rather than importing a completed file:

```sh
set -o pipefail
soptraz telemetry watch --interval 10s --format ndjson |
  signal watch-soptraz-telemetry \
    --relay-url https://relay.example.internal:8443 \
    --relay-token-file ./workstation-01.credential.json \
    --relay-ca-bundle ./relay-ca.pem \
    workstation-01 linux amd64
```

`watch-soptraz-telemetry` reads one complete snapshot at a time from stdin, emits its validated observation batch locally, and forwards every fresh sample as an independent Relay batch. One process keeps a single session and strictly increasing sequence across those batches. Relay forwarding is capped at one request per second (Field's minimum watch interval is 10 seconds), requires the same per-device credential and verified TLS, and stops on malformed input, stale/future measurements or a failed bounded send. The pipe does not create an offline queue; after restart the Node starts a new Relay session and only new samples are delivered. Ctrl+C stops the pipeline. Without Relay flags, the command only converts the incoming stream locally and performs no network I/O.

Do not substitute repeated `pc-check --json` diagnostics for this telemetry exporter. The exporter is intentionally a separate read-only contract and excludes diagnostic findings and detailed process data.

## 5. Optional local PhoneBox fleet output

To show the derived fleet summary in a PhoneBox Agent installed on the Relay host, enable the publisher explicitly when starting the Relay:

```sh
signal relay serve \
  --listen 0.0.0.0:8443 \
  --allow-remote \
  --credential-file /var/lib/signal-relay/credentials.json \
  --state-file /var/lib/signal-relay/relay-state.json \
  --tls-cert /etc/signal-relay/tls/relay-chain.pem \
  --tls-key /etc/signal-relay/tls/relay-key.pem \
  --phonebox-publish \
  --phonebox-port 8765 \
  --phonebox-publish-interval 30s
```

The PhoneBox output client always connects to IPv4 loopback on the Relay host. The default port is 8765; only a locally configured Agent port may be selected, and browser-blocked ports are rejected. Publication is disabled unless `--phonebox-publish` is present. The interval is bounded from 10 seconds to 1 minute (30 seconds by default), shorter than the fixed 90-second push TTL.

The Relay publishes once at startup and refreshes on each interval, even when Nodes stop sending. This lets the derived online/stale/offline status age forward without a new Node batch. Only the latest bounded `signal.fleet.v1` summary is sent to the exact `soptraz.signal.fleet` push key. The publisher does not use a webhook key, add a Node-facing endpoint or send fleet state to a remote PhoneBox.

A failed PhoneBox request is logged to stderr and retried at the next interval using the latest Relay snapshot; there is no queue of historical summaries. Keep the PhoneBox Agent on the Relay host and ensure the widget is installed separately. Agent 0.11.7 live compatibility remains unverified; a successful HTTP push in a local test is not an end-to-end PhoneBox/widget certification.

The summary joins the local credential registry with the latest Relay state. Every active enrolled device is included: a device that has never delivered a Node batch appears as `unknown`, with `lastSeen: null` and empty metric/finding arrays. Revoked credential records remain as administrative tombstones but are excluded from the current fleet summary. Inventory is read-only and is not persisted into the observation-state file.

## 6. Verify the deployment

Start one Node and confirm that its local command continues to emit NDJSON and that the sender reports no Relay error. Repeat with a second Node using a different device ID, token file and the same Relay URL/CA.

The automated test `TestTwoNodeClientsShareRelayWithoutCrossDeviceStateOrCredentials` exercises two concurrent HTTPS clients against one local TLS Relay. It checks distinct credentials, independent sequence progression, isolated per-device observations, rejection of a token used against the other device's route, and recovery of both device states after reopening the state file.

Run the test from the repository root with:

```sh
go test ./internal/relay -run TestTwoNodeClientsShareRelayWithoutCrossDeviceStateOrCredentials -count=1
```

This is an in-process test using a local TLS test server and test CA. It does **not** verify DNS, real network paths, firewalls, external certificate issuance, host service management, Windows ACLs or a live PhoneBox Agent on two physical machines. Those require a separate operator-run deployment check and must not be described as completed by the Go test.

The current implementation has no remote status or administration endpoint. Credential metadata can be listed locally only while the Relay is stopped:

```sh
signal relay credential list --state-file /var/lib/signal-relay/credentials.json
```

The list command returns device IDs, generations and timestamps, not bearer tokens.

## 7. Rotate or revoke a Node credential

Rotation is an immediate replacement: when the new verifier is persisted, the previous token becomes invalid. There is no overlapping-token grace period. Plan a short interruption for that Node.

1. Stop the Relay.
2. Issue a new one-time token into a protected output file:

   ```sh
   umask 077
   signal relay credential rotate \
     --state-file /var/lib/signal-relay/credentials.json \
     --device-id workstation-01 > workstation-01.credential.json
   chmod 600 workstation-01.credential.json
   ```

3. Deliver the new file to the matching Node using the protected channel and replace its old token file.
4. Restart the Relay and restart the Node process so it reads the new credential.
5. Confirm that the Node forwards successfully. Securely delete the superseded token file in accordance with the organization’s secret-handling policy.

To disable a device, stop the Relay and run:

```sh
signal relay credential revoke \
  --state-file /var/lib/signal-relay/credentials.json \
  --device-id workstation-01
```

Then restart the Relay. Revoked device IDs remain as tombstones and cannot be silently re-enrolled; explicitly rotate only an active credential, or follow the operator's approved replacement-device procedure.

Because the current credential backend is file-based and locked by the server, credential rotation/revocation is not zero-downtime and cannot be performed through HTTP.

The end-to-end regression test `TestNodeCredentialRotationAndRevocationAcrossTLSRestarts` exercises enrollment, a successful TLS send, a stopped-Relay credential rotation, rejection of the superseded token, successful delivery with the new token, revocation, and rejection of the revoked token after another restart. It also verifies that rejected authentication does not change the latest stored observation. Run it with:

```sh
go test ./internal/relay -run TestNodeCredentialRotationAndRevocationAcrossTLSRestarts -count=1
```

## 8. Rotate the TLS server certificate or CA

For a renewed server certificate signed by the same trusted CA:

1. Install the new certificate chain and matching private key with the required file ownership and permissions.
2. Restart the Relay so it loads the new pair.
3. Confirm that Nodes can still validate the endpoint and forward a fresh batch.

For a CA change, use an overlap:

1. Distribute a PEM trust bundle containing both the old and new CA roots to all Nodes.
2. Confirm that the Node configuration references the updated bundle.
3. Install the new server certificate/key and restart the Relay.
4. Verify Node forwarding.
5. Remove the old CA root from Node trust bundles after the fleet has moved to the new certificate.

The Node trust bundle is additive to system roots. Keep private CA keys under the CA operator's control; only CA certificates belong in the Node trust bundle. Do not distribute the Relay private key to Nodes.

## 9. Operational boundaries

- Keep the Relay credential registry and observation state private and backed up according to the pilot's data-retention policy. State contains telemetry and replay positions; credentials contain verifiers and device metadata.
- Do not share the same file paths between credential and observation state stores.
- Do not run two Relay instances against these files or use a shared network filesystem.
- The optional Signal Node outbox persists batches locally across normal process restarts. It is single-process, bounded, per-device and at-least-once; it does not backfill or make the Relay backend highly available. Without it, outages create gaps.
- The Relay protocol currently isolates credentials and state by device ID, but has no organization/tenant identifier or tenant-scoped administrative boundary. Treat one Relay deployment as one administrative trust domain until a tenant model and authorization review are implemented.
- A Relay restart reloads the file-backed state and credentials, but an interrupted or unclean shutdown may require lock-file inspection.
- There is no remote enrollment, rotation or revocation endpoint, no remote command API and no automatic SOPTRAZ diagnostic execution.
- PhoneBox Agent 0.11.7 live compatibility and two-physical-Node validation remain separate release gates.
- Complete a security review and move to a reviewed transactional multi-instance store before production or high-availability deployment.
