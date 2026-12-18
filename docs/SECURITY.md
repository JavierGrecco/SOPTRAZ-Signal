# Security and privacy model

## Trust boundaries

- A Signal Node is trusted only as the holder of one device credential and the source adapters enabled locally.
- The Signal Relay is the only multi-machine ingress and validates every message before aggregation.
- PhoneBox is an optional local input/output adapter. Its keys and local API are not fleet credentials.
- SOPTRAZ Field reports may contain sensitive technical evidence and stay source-owned. Signal imports only fields required for a stated correlation.

## Authentication and transport

- Each Node receives a unique, revocable credential bound to one opaque device ID.
- Node-to-Relay traffic uses TLS with certificate verification. Tailscale may be used as a network overlay, not as a reason to disable TLS validation.
- Credentials are sent in an Authorization header, never in query strings or logs.
- The Relay enforces payload caps, per-node rate limits, schema validation, session IDs and sequence/replay checks.
- Credentials must be stored using a platform secret store where available; a production Relay must store only a suitable one-way verifier, not plaintext node secrets.
- The PhoneBox webhook key is never copied to Nodes. A local Relay posts to the local PhoneBox endpoint without a key.

## PhoneBox restrictions

- The PhoneBox adapter connects to loopback only and reads `GET /api/state` locally.
- It allow-lists and extracts the `pc` object only. It discards the rest of the state envelope and never writes it to logs, disk or the Relay.
- Signal does not read PhoneBox's `config.json`, phone key, webhook key, Home Assistant credentials or other secrets.
- Signal does not use PhoneBox's remote paired-phone key. A remote Signal Node talks to Signal Relay, not to the PhoneBox LAN API.
- The output adapter posts one bounded aggregate key to PhoneBox on loopback. It does not modify PhoneBox settings.

## Data minimization

Default exclusions:

- serial numbers, MAC addresses and hardware UUIDs;
- account names, home directories, file paths and process command lines;
- environment variables, document contents, browser history and secrets;
- network payload captures and destination lists;
- full event logs or raw diagnostic bundles.

Use opaque random device IDs. A display alias is optional and user-controlled. Diagnostic reports are imported by explicit action and must be redacted or filtered before fleet distribution.

## Execution safety

Signal is a data transport and correlation service, not a remote management agent.

- No shell, arbitrary command execution, remote scripts, process termination, service control or configuration changes.
- No remote task/repair API.
- No automatic collection of heavyweight diagnostics.
- No action is triggered by a Finding. Findings are informational and require a technician to act in SOPTRAZ Field.

## Operational safeguards

The production design must include request/body size limits, timeouts, concurrency bounds, rate limits, structured redacted logs, secure defaults, credential rotation/revocation, replay protection, stale-device handling and tests for malformed input. The security review is a release gate, not a post-release task.
