# Local smoke test — macOS Apple silicon

This guide validates the current PhoneBox input and push integration on an Apple-silicon Mac. It does **not** certify persistent multi-device history: the resident companion, read-only history credential and historical fleet widget are still planned work.

## 1. Check the Mac and toolchain

Open Terminal as your normal logged-in user. Do not run PhoneBox or Signal with `sudo`.

```sh
uname -m
sw_vers
go version
go env GOOS GOARCH
```

Expected architecture and target:

- `uname -m`: `arm64`
- `go version`: `go1.27.5`
- `go env GOOS GOARCH`: `darwin` and `arm64`

Signal's `go.mod` pins Go 1.27.5. Install the native Apple ARM64 package from [go.dev/dl](https://go.dev/dl/) or use the current Homebrew Go formula. Go 1.27.5 is available as a native `darwin/arm64` toolchain.

## 2. Install and start PhoneBox

Use the official PhoneBox setup instructions. On macOS the setup script installs the Agent for the current user and starts its launchd agent:

```sh
curl -fsSL https://raw.githubusercontent.com/ersinkoc/phonebox/main/setup.sh | bash
```

The upstream setup page supports Apple silicon and Intel Macs. Run it as your user, not with `sudo`. Use only the official [PhoneBox repository/releases](https://github.com/ersinkoc/phonebox).

Check that the local Agent responds:

```sh
curl -fsS http://127.0.0.1:8765/api/info
```

The JSON must include a `version` field. Signal currently source-review allows Agent 0.11.7 and 0.11.8. If PhoneBox uses a custom port, find the saved port in:

```text
~/Library/Application Support/PhoneBox/config.json
```

Then pass that port to Signal using `--port <port>`. The PhoneBox local API is intentionally loopback-only.

On macOS, PhoneBox 0.11.8 did not change the LocalPeer account restriction introduced for Windows/Linux. Run Signal as the same logged-in user that runs PhoneBox. Do not expose the local Agent port to the network.

## 3. Get Signal and run its automated checks

```sh
git clone https://github.com/JavierGrecco/SOPTRAZ-Signal.git
cd SOPTRAZ-Signal
git switch main
git pull --ff-only
go test ./...
go vet ./...
go build -o ./signal ./cmd/signal
./signal version
```

The `main` CI also runs Go tests, vet, build and example validation on a native macOS ARM64 runner. The separate PostgreSQL integration test runs in CI; PostgreSQL is not needed for this local PhoneBox smoke test.

## 4. Read the local PhoneBox metrics (no Relay, no upload)

```sh
./signal watch-phonebox --device-id macbook-local --once
```

This writes a JSON array to the terminal with up to seven allow-listed observations:

- CPU utilization and temperature
- RAM used and total
- Network download and upload
- Uptime

Some values can legitimately be `null` or unavailable on macOS. Signal must preserve that as unknown rather than inventing zero. The adapter uses a collection-time proxy because PhoneBox's root `ts` is the state-frame time, not an exact per-metric sample time.

For a short live local stream:

```sh
./signal watch-phonebox --device-id macbook-local --interval 30s
```

Stop with Ctrl+C. The minimum allowed interval is 20 seconds; the default is 30 seconds. The local watcher does not contact a Relay unless you explicitly supply Relay flags.

## 5. Push a PhoneBox-only summary to the widget

Keep PhoneBox Agent running, then execute:

```sh
./signal publish-fleet --device-id macbook-local
```

This command:

1. Reads one fresh PhoneBox sample through loopback.
2. Builds a bounded single-device `signal.fleet.v1` summary.
3. Pushes it to `soptraz.signal.fleet` on the local Agent.
4. Requires PhoneBox to acknowledge the push.

It does not require SOPTRAZ Field, a `pc-check` report, a Relay, PostgreSQL or any PhoneBox key. The pushed value expires after 90 seconds. Re-run the command to refresh it.

To add diagnostic context later, explicitly provide a separately generated report:

```sh
./signal publish-fleet --device-id macbook-local --pc-check-report ./pc-check.json
```

That enrichment is optional and is not required for this smoke test.

## 6. Install and show the declarative PhoneBox widget

1. In PhoneBox on the computer, open **Settings → General → Plugins**.
2. Choose **Install from a folder…** and select:
   `integrations/phonebox/plugin/soptraz-signal`
3. Review its one push permission, enable **SOPTRAZ Signal**, and add **Plugins → SOPTRAZ Signal → Fleet summary** to a page.
4. Open that PhoneBox page on a supported panel (the PhoneBox Android app or a supported desktop/browser panel).
5. Run `./signal publish-fleet --device-id macbook-local` again while the page is open.

The current widget displays a **latest single-host fleet summary**, not the future 24-hour/7-day history chart. Its push is local and short-lived. The plugin has no network calls, shell, credentials or PhoneBox state-field permissions.

## 7. What a successful test proves — and what it does not

A successful local run proves that this Mac's Go/Signal binary can talk to the installed PhoneBox Agent, parse the allow-listed PC snapshot, create the current fleet-summary contract and push it to the local PhoneBox Agent. It does not prove:

- persistent history or trends across time;
- remote ingestion to a Relay or PostgreSQL;
- multi-device/team fleet display or operator RBAC;
- a resident Edge Companion / Display Bridge service;
- a live compatibility certification for every PhoneBox version/platform;
- a redistributable Community add-on release (Signal still needs a project licence).

## Troubleshooting

- **Connection refused:** start PhoneBox Agent; confirm `127.0.0.1:8765` or pass the configured custom port.
- **Unsupported PhoneBox version:** capture the exact `version` from `/api/info`; do not bypass the version gate.
- **No advancing sample:** wait a second and retry; Signal refuses repeated `pc.runId` / `pc.seq` samples as fresh evidence.
- **Missing CPU temperature:** it can be unavailable on a particular Mac/OS sensor path; this does not invalidate the rest of the snapshot.
- **Widget does not update:** make sure it is enabled and placed on the open PhoneBox page, then publish again before the 90-second TTL expires.
- **Port differs:** pass `--port <port>` to both `watch-phonebox` and `publish-fleet`.

Do not open PhoneBox's local settings port on the LAN, share its phone/webhook keys, or run the Signal client as a different service account.
