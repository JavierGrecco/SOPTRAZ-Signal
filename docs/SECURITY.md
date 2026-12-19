# Security and privacy model

## Trust boundaries

- A Signal Node is trusted only as the holder of one device credential and the source adapters enabled locally.
- The Signal Relay is the only multi-machine ingress and validates every message before aggregation.
- PhoneBox is the primary presentation target, but remains a separate local trust boundary. Its keys and local API are not Signal fleet credentials.
- SOPTRAZ Field reports may contain sensitive technical evidence and stay source-owned. Signal imports only fields required for a stated correlation.

## Authentication and transport

- Each Node receives a unique, revocable credential bound to one opaque device ID.
- Node-to-Relay traffic uses TLS with certificate verification. Tailscale may be used as a network overlay, not as a reason to disable TLS validation.
- Credentials are sent in an Authorization header, never in query strings or logs. The optional Node sender does not follow redirects or use environment/system HTTP proxies.
- The Relay enforces payload caps, per-node rate limits, schema validation, timestamps, sequence and replay checks. The initial HTTP handler uses a TLS 1.2+ server, a bounded header/body timeout profile, a 1 MiB body cap, 32 concurrent requests by default and a per-node token bucket.
- Credentials must be stored using a platform secret store where available; a production Relay must store only a suitable one-way verifier, not plaintext node secrets.
- The PhoneBox webhook key is never copied to Nodes. A local Relay posts to the local PhoneBox endpoint without a key.
- Node bearer credentials are returned only once by local enroll/rotate commands. Capture them through a protected console/session into a secret manager or a private per-Node token file; do not paste them into tickets or logs. The Relay credential registry stores only SHA-256 verifiers, not plaintext tokens. The Node token file necessarily contains the bearer secret and must be protected (0600 on Unix, restrictive ACLs on Windows).

The initial `signal.node-batch.v1` payload limits and freshness/replay ordering rules are specified in [Relay Node batch protocol](RELAY_PROTOCOL.md). The Relay package provides a strict decoder, process-local and file-backed replay primitives, and a file-backed per-node credential registry. The credential registry issues random 256-bit bearer tokens once, persists only SHA-256 verifiers, supports rotation/revocation, and performs constant-time digest comparisons. Its local file backend uses a one-process exclusive lock and private directory; it is not database-grade, does not coordinate multiple Relay instances, and is exposed only through local CLI administration. The TLS-only HTTP ingest handler binds the authenticated device ID to the URL and batch identities before state mutation. Credential management remains local CLI only; there is no remote admin API. Because the serving process holds the credential store's exclusive lock, stop the Relay before running local enroll/rotate/revoke/list commands, then restart it to load the new registry. The Relay package also has a combined file-backed snapshot that persists a device's sequence/session position and latest observations atomically before updating live memory. It is still single-process and not database-grade. The Relay branch includes TLS 1.2+ HTTPS ingress, a 1 MiB body cap, 16 KiB header cap, read/write/idle timeouts, a 32-request default concurrency cap and a per-node token bucket (120 requests/minute, burst 20). Configuration is hard-capped at 256 concurrent requests, 60,000 requests/minute and burst 1,000. The CLI defaults to `127.0.0.1:8443`; non-loopback binds require `--allow-remote`. The optional Node sender is implemented but not live multi-machine certified. It verifies the TLS certificate against system roots plus an optional operator-provided PEM CA, disables proxies and redirects, sends the bearer token only in the Authorization header, and reads the token from a private regular file (mode 0600 on Unix; ACLs on Windows). It has a bounded retry schedule. When `--relay-outbox-file` is enabled, a private per-device file stores only the latest unacknowledged snapshot, is protected by a process-exclusive lock and restrictive permissions, and is cleared only after a validated ACK. It contains no bearer credential and is not a historical queue; on Windows its directory and file must be ACL-restricted. A restart creates a new sender session and submits only the latest retained snapshot, not an unsent history. A deterministic local two-Node TLS integration test covers concurrent client ingress, independent credentials/state, cross-device token rejection and file-state recovery, but it does not validate two physical hosts or real network infrastructure. The [Relay deployment and rotation runbook](RELAY_DEPLOYMENT.md) documents the operator process. This is still a single-process file-backed implementation, not a production/multi-instance Relay. The in-memory replay primitive must not be used to protect a deployed service; neither file store is approval to expose unauthenticated ingress.

## PhoneBox restrictions

- The PhoneBox adapter connects to a fixed loopback address only; it cannot be configured with a remote host or proxy.
- It reads `GET /api/info` only to obtain the agent version. Fields such as config path, log path, ADB configuration and device lists are discarded.
- The initial exact version pin is PhoneBox Agent `0.11.7`, source-inspected but not yet live-integration-certified. PhoneBox Agent `0.11.8` (released 2026-12-19) is not yet allow-listed by Signal. Missing or different versions are refused before `/api/state` is requested; a production support claim requires a live test.
- Agent 0.11.8 on Windows and Linux refuses loopback requests from programs owned by a different OS account. The local Signal collector and publisher must run under the same OS user as PhoneBox Agent. Do not bypass LocalPeer, proxy the Agent's local settings API onto the network or weaken the upstream check. macOS needs separate validation.
- This OS-account check is **not per-process authentication**. Other programs running as the same OS user remain within the local trust boundary, and elevated administrators/root may have broader access. It does not protect Signal secrets from a compromised account. Protect the companion's Relay credentials with restrictive OS permissions/ACLs and do not treat LocalPeer as a substitute for TLS, scoped Signal credentials or host hardening.
- It reads `GET /api/state` locally and extracts only the root timestamp and explicitly allow-listed scalar fields below `pc`.
- The rest of the state envelope is discarded and never written to logs, disk or the Relay. This includes host name, events, rules, media, privacy, disk labels and other panel data.
- Response bodies are capped, requests time out, redirects are refused and unknown state fields are not retained.
- Signal does not read PhoneBox's `config.json`, phone key, webhook key, Home Assistant credentials or other secrets.
- The PhoneBox phone key is used by paired phones for LAN state access; Signal does not use it. The webhook key does not authorize `/api/state`.
- The output adapter posts one bounded aggregate key to PhoneBox on loopback. It does not modify PhoneBox settings. The future history bridge is per-host and same-user; a central Relay running under another OS account must not post directly to the Agent.

## Data minimization

Default exclusions:

- serial numbers, MAC addresses and hardware UUIDs;
- account names, home directories, file paths and process command lines;
- environment variables, document contents, browser history and secrets;
- network payload captures and destination lists;
- full event logs or raw diagnostic bundles;
- PhoneBox host name, disk labels, GPU model names and non-`pc` state.

Use opaque random device IDs. A display alias is optional and user-controlled. Diagnostic reports are imported by explicit action and must be redacted or filtered before fleet distribution.

## Execution safety

Signal is a data transport and correlation service, not a remote management agent.

- No shell, arbitrary command execution, remote scripts, process termination, service control or configuration changes.
- No remote task/repair API.
- No automatic collection of heavyweight diagnostics.
- No action is triggered by a Finding. Findings are informational and require a technician to act in SOPTRAZ Field.

## Operational safeguards

The production design must include request/body size limits, timeouts, concurrency bounds, rate limits, structured redacted logs, secure defaults, credential rotation/revocation, replay protection, stale-device handling and tests for malformed input. The security review is a release gate, not a post-release task.
