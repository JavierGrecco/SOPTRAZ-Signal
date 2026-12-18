# SOPTRAZ Signal — PhoneBox plugin

A declarative, read-only PhoneBox widget for the Signal fleet summary.

## Requirements

- PhoneBox Agent and panel with plugin API 1 support; the manifest requires PhoneBox 0.11.7 or later.
- A local SOPTRAZ Signal installation capable of running `signal publish-fleet`.
- The PhoneBox agent must be on the same computer as the Signal publisher.

## Install from a folder

1. Open **PhoneBox → Settings → General → Plugins**.
2. Choose **Install from a folder…** and select this `soptraz-signal` folder.
3. Review the manifest and its single push permission. Keep the plugin off until you have reviewed the permission.
4. Switch **SOPTRAZ Signal** on.
5. Open **Settings → Pages → Add widget → Plugins → SOPTRAZ Signal → Fleet summary**.

The plugin reads exactly one pushed key: `soptraz.signal.fleet`. It declares no PhoneBox state reads, no network, no storage and no commands. It only renders the pushed summary.

## Publish a summary

Generate a read-only SOPTRAZ report separately, then run from the same computer:

```sh
signal publish-fleet --device-id workstation-01 --pc-check-report ./pc-check.json
```

The publisher samples the local PhoneBox Agent, imports the explicitly supplied report, checks the supplied host metadata, and pushes the summary with a 90-second TTL. Signal does not execute SOPTRAZ and does not create continuous diagnostics.

## Data shown

The widget displays the supplied fleet node status, a bounded set of scalar metrics, and diagnostic-context findings. Values are shown as text. Metrics retain their source names and units; PhoneBox's RAM values use GiB while the SOPTRAZ report's memory summary uses bytes or percent. The plugin does not calculate a RAM comparison or call either source corroboration.

The pushed summary is sent by the local Signal process to the PhoneBox agent on loopback, then PhoneBox delivers the enabled plugin's declared pushed value to a device whose page uses this widget. The plugin itself makes no requests and does not contact another host. The push expires after 90 seconds unless refreshed.

## Remove

Remove the widget from pages first, then go to **Settings → General → Plugins**, switch the plugin off and remove it. The widget stops receiving the pushed value when the plugin is disabled or removed.

## Compatibility and licence

PhoneBox's plugin API is pinned to version 1 and `minPhoneBox` is set to 0.11.7. This is a conservative declaration, not evidence that every PhoneBox platform has been tested. The plugin has not yet been live-certified against an installed PhoneBox Agent 0.11.7.

PhoneBox's current plugin runtime disables plugins on iOS, older Android and Android 10 single-process mode; Android 10+ needs a recoverable separate renderer. Desktop/browser panels can run plugins, but a frozen plugin may require a panel reload. These are PhoneBox upstream constraints; check its current platform documentation before installation.

The repository currently has no selected open-source licence. The accompanying LICENSE file is a notice only and grants no redistribution or reuse rights. Do not publish this plugin as a community add-on until the project licence is selected and a real PhoneBox installation test has passed.
