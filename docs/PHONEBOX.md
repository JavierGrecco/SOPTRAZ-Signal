# PhoneBox companion and upstream visibility

> **Product direction:** [Fleet history and community strategy](strategy/PHONEBOX-FLEET-HISTORY.md) defines PhoneBox as the primary user-facing product target, with SOPTRAZ Field as optional diagnostic enrichment. This page remains the detailed adapter contract and upstream record.

## Decision: no fork

SOPTRAZ Signal will not fork or vendor [PhoneBox](https://github.com/ersinkoc/phonebox).

The PhoneBox maintainer explicitly confirmed that a loopback companion reading `GET /api/state` and posting a value through the local `/api/push/{key}` API is an established add-on pattern. No PhoneBox source needs to be modified for the first integration.

- Signal owns the Node/Relay and PhoneBox adapters.
- A small declarative PhoneBox plugin renders the pushed fleet summary.
- PhoneBox remains an external dependency with a version compatibility allow-list.
- No PhoneBox source code is copied into this repository.

A fork would add ongoing upstream merge/release work without providing a required capability. Reconsider only if an actual integration requirement cannot be met through the supported local API or a narrowly scoped upstream change.

## What the maintainer confirmed

See [PhoneBox issue #1993 and the maintainer's answer](https://github.com/ersinkoc/phonebox/issues/1993#issuecomment-7840450007).

1. Reading `GET /api/state` on loopback and posting to `/api/push/{key}` on the local agent are acceptable companion patterns.
2. Signal should extract only `pc` from the state frame and discard the rest.
3. There is no stable external contract for `/api/state`; it is the panel's frame and can change.
4. `GET /api/info` returns the agent `version`, which companions should use to reject untested versions.
5. The push API is the stable surface for add-ons.

The discussion issue was closed by the maintainer to keep the tracker tidy; this was a response to the design questions, not a rejection or a Community add-on approval.

## PhoneBox to Signal (local input)

The adapter connects only to `127.0.0.1` on the PhoneBox local agent port (8765 by default). It reads `GET /api/info` first and retains only the `version` field. The code allow-list contains **PhoneBox Agent 0.11.7 and 0.11.8**. Both are source-reviewed, not live-certified. In 0.11.8 the seven PC fields Signal reads are unchanged; the Agent added an optional battery field, which Signal ignores. The code intentionally ignores any fields outside its explicit allow-list. Do not describe either version as fully supported until the installed-Agent smoke test has passed.

**Same-user constraint from Agent 0.11.8:** on Windows and Linux, the Agent now refuses local loopback requests from programs belonging to a different OS account. The Signal collector and publisher must therefore run under the same OS user as PhoneBox Agent. A central Relay service running as another account must not directly access the local Agent. macOS did not receive the LocalPeer account check change in 0.11.8; a local Apple-silicon test can run as the normal logged-in user. Never bypass this control, proxy the local Agent port to the network or weaken PhoneBox's local security boundary. See [PhoneBox 0.11.8 release](https://github.com/ersinkoc/phonebox/releases/tag/v0.11.8) and [upstream PR #2067](https://github.com/ersinkoc/phonebox/pull/2067).

For a supported version, the adapter reads `GET /api/state` and retains the root frame timestamp plus an allow-listed subset of `pc`. The root `ts` is generated while the response is assembled; it is not the measurement timestamp of the cached `pc` values. Signal uses its own collection time as an explicit timestamp proxy and uses `pc.runId` plus `pc.seq` to identify and suppress repeated or regressing SystemMonitor samples. It does not present repeated state frames as new measurements. Reading `/api/state` also calls `SystemMonitor.Read()`, which marks the panel as recently reading PC metrics; PhoneBox's GPU demand window is 15 seconds, so a polling interval shorter than that can keep GPU sampling active whenever an enabled widget requests GPU data. Signal therefore defaults to 30 seconds and enforces a 20-second minimum. A single read can still activate that window for up to 15 seconds.



- CPU utilization and temperature;
- RAM used and total;
- network download/upload rates;
- system uptime.

It does not retain host name, disk labels, GPU names, event/rule/media/privacy data, paths, ADB details or other state fields. The schema preserves unavailable CPU readings as `unknown`, not zero. PhoneBox network rates are bytes/second, start at zero until two successful counter samples, and retain the last good value after a sampling failure; there is no separate freshness bit, so Signal carries that limitation with network observations.

The PhoneBox phone key and webhook key are not used. A paired phone uses its own PhoneBox key for LAN state access; Signal instead reads the local agent on the same host. The webhook key is not a read credential for `/api/state`.

## Signal to PhoneBox (local output)

The long-term history publisher must run as a per-host companion under the same OS account as PhoneBox Agent on Windows/Linux 0.11.8+. Do not assume that the Relay service can push from a different service account. The existing direct Relay-to-local-Agent option remains suitable only when the Relay and Agent share the required local identity and the deployed Agent version permits it.

The Signal publisher validates the typed fleet-summary contract, caps the serialized body at PhoneBox's 64 KiB input limit, uses a fixed key and sets a 90-second TTL so an abandoned value expires. It checks the HTTP response and the returned key/version acknowledgement.

The one-shot `signal publish-fleet` command now wires this publisher into a single-host lifecycle: it reads a fresh PhoneBox sample on loopback, builds a bounded fleet summary and publishes it to `POST /api/push/soptraz.signal.fleet`. It can run with PhoneBox alone; an explicitly supplied SOPTRAZ `pc-check --json` report is optional diagnostic context. Without Field, it creates no finding. With Field, the entry is single-source context only; it does not compare RAM metrics or claim corroboration. Signal does not launch SOPTRAZ.

The publisher is loopback-only in production and sends no Authorization token. PhoneBox classifies `/api/push` as a webhook for network senders; local loopback senders do not need the webhook key. This is a working code path with simulated HTTP integration tests for Agent 0.11.7/0.11.8, not a live-certified installation or a running Relay. On PhoneBox 0.11.8 Windows/Linux, it must execute as the Agent's OS user. The match on device ID/platform/architecture is not cryptographic identity proof.

Remote Nodes must send only to Signal Relay with their own per-node credentials. They must never call PhoneBox's webhook endpoint and never receive the global PhoneBox webhook key.

## Why the PhoneBox plugin is not the companion

The current declarative plugin design is intentionally restricted: no `exec`, sidecars, HTTP/network requests or secrets. That is the right boundary. Signal's Node/Relay performs I/O and processing; the plugin is a read-only renderer with one exact pushed key:

```json
{
  "reads": {
    "state": [],
    "push": ["soptraz.signal.fleet"]
  }
}
```

The current package is in `integrations/phonebox/plugin/soptraz-signal/`:
- `plugin.json` declares API 1, `soptraz.signal.fleet` only, and no state reads.
- `fleet.html`, `fleet.css`, and `fleet.js` render only the bounded summary and insert pushed content as text.
- `locales/en.json`, `icon.svg`, `README.md`, and a no-license-grant notice complete the folder.

The package has a conservative `minPhoneBox: 0.11.7` declaration. This is not proof of live compatibility. The [install and validation guide](PHONEBOX_WIDGET.md) lists the remaining real-agent/platform checks.

## How our work becomes visible in PhoneBox

PhoneBox's README has a **Community add-ons** section. Add-ons are written and maintained by their authors; PhoneBox does not review or ship them.

The maintainer has specified the prerequisites for a future listing:

1. Publish a public, installable companion release.
2. Document exactly what the add-on reads, stores and sends.
3. In the README's "What it sends outside the PC" column, identify the Signal Relay host, the precise data sent, the frequency and how to turn it off.
4. State the PhoneBox Agent versions actually tested.
5. Include a reproducible installation/uninstallation path and screenshots.

We should not submit a placeholder listing. Once those prerequisites are met, we will open a focused upstream PR changing only the Community add-ons table. Signal remains the maintained project; PhoneBox does not need to ship or review its code.

## When an upstream change would be justified

If the compatibility adapter becomes too fragile or a narrow versioned `pc` export is genuinely needed, open an upstream issue with the exact fields consumed and why. The maintainer invited that approach. Prefer a small documented read-only export interface over a fork.


## Local Node command

The first runnable Node path is documented in [docs/NODE.md](NODE.md). It polls the local PhoneBox Agent at a configurable interval (30 seconds by default, 20 seconds minimum), validates the seven allow-listed observations, updates a bounded in-memory snapshot and writes one JSON-array frame per successful poll to stdout.

Example:

    go run ./cmd/signal watch-phonebox --device-id workstation-01 --interval 30s

This is a local collection loop only. It does not forward data to a Relay, push to PhoneBox or launch SOPTRAZ diagnostics. Use the separate `publish-fleet` command for the explicit one-shot local publish described above. Agents 0.11.7 and 0.11.8 remain source-reviewed rather than live-integration-certified; the live fixture is still a release gate.
