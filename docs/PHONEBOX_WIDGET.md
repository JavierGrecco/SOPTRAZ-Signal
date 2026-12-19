# PhoneBox widget integration

## Package

The declarative widget lives in `integrations/phonebox/plugin/soptraz-signal/`. Its manifest requires PhoneBox plugin API 1 and declares only the exact `soptraz.signal.fleet` push key. `reads.state` is empty: the widget does not need PhoneBox's broad `pc`, audio, ping or media state because Signal already normalizes and publishes its own summary.

PhoneBox plugin frames are sandboxed and receive only the pushed keys and state fields declared by their manifest, plus their own options. The plugin reads the declared push event and inserts untrusted values with DOM text APIs, never HTML parsing. No network, storage, shell, sidecar or remote command interface is used.

## Install

1. In PhoneBox, open **Settings → General → Plugins**.
2. Select **Install from a folder…** and choose `integrations/phonebox/plugin/soptraz-signal`.
3. Review its author, version, licence notice and the single push key it reads.
4. Enable the plugin and add **Plugins → SOPTRAZ Signal → Fleet summary** to a page.

This widget is the primary planned user experience for Signal, but installation remains opt-in. Signal's history service and CLI must continue to work without PhoneBox.

## Publish

Run this on the computer where PhoneBox Agent is listening on loopback:

```sh
signal publish-fleet --device-id workstation-01

# Optional: enrich the PhoneBox-only summary with a separately generated Field report
signal publish-fleet --device-id workstation-01 --pc-check-report ./pc-check.json
```

The CLI reads only the explicit report file/stdin, the allow-listed local PhoneBox state and the local PhoneBox push endpoint. It publishes one typed `signal.fleet.v1` object with the fixed key and a 90-second TTL. The request is loopback-only and carries no PhoneBox webhook token.

The plugin receives the full declared fleet-summary value when a page displaying its widget is open. That value includes opaque device IDs, platform labels, scalar metrics with units/timestamps/availability, and a short diagnostic-context finding. It does not contain raw process lists, event text, disk paths, host names, credentials, or raw SOPTRAZ report fields.

## Evidence and timing

PhoneBox readings use the current adapter's collection-time proxy and may represent cached SystemMonitor samples; the sample sequence is used to suppress repeated frames. SOPTRAZ `pc-check` remains a one-shot report; its report timestamp is not each module's precise sampling time. The widget displays both sources without asserting equivalence or corroboration. In particular, it does not compare `memory.used` in GiB with `system.memory.used_bytes` in bytes.

A published value expires after 90 seconds unless Signal refreshes it. There is no continuous SOPTRAZ diagnostic job and no background publisher in this milestone.

## Compatibility and release gate

The manifest declares `minPhoneBox: 0.11.7`; this declaration is not a compatibility certification. The Signal local reader's source-reviewed allow-list contains 0.11.7 and 0.11.8, but neither has passed a live installed-Agent test. The seven PC fields used by Signal are unchanged in 0.11.8; the newly optional battery field is ignored.

PhoneBox 0.11.8 adds a Windows/Linux local-peer check that refuses connections from another OS account. The future local Signal companion must run under the same account as PhoneBox Agent for both reading and pushing. A Relay service running as a separate account must not connect directly to the local Agent. Do not disable or circumvent this protection.

Before marking this integration release-ready, verify:

- folder install and review dialog on real PhoneBox Agent 0.11.7 and 0.11.8 installations;
- enable, add widget, receive push, render initial snapshot and render update;
- plugin off/removed/expired push placeholders and TTL behavior;
- Android 10+ with a recoverable renderer and desktop/browser panel;
- repeat the complete flow on every source-reviewed Agent version, with special attention to same-user access on Windows/Linux 0.11.8;
- verify that iOS, older Android and Android 10 single-process mode keep plugins disabled as the upstream runtime specifies;
- uninstallation and sanitized live fixtures.

PhoneBox's upstream runtime has platform-specific safety gates. Its current plugin design documents plugins as disabled on iOS; on Android, they run only where a separate renderer process can be recovered (Android 10+ with that capability), while older Android and Android 10 single-process mode keep plugins off. Desktop browser panels and the Settings preview can run plugins, but a frozen plugin may require closing or reloading that browser panel. These are upstream runtime constraints, not Signal workarounds. Verify the actual PhoneBox build and device before relying on this widget. Where the upstream self-test or recovery check fails, PhoneBox disables plugins rather than weakening those controls.

## Licensing

The repository licence has not been selected. The plugin manifest therefore says `SEE LICENSE` and its LICENSE file explicitly grants no reuse rights. Do not submit it for public redistribution or PhoneBox's Community add-ons list until the project owner chooses a licence.
