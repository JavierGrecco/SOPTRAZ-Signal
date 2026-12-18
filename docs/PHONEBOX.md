# PhoneBox companion and upstream visibility

## Decision: no fork

SOPTRAZ Signal will not fork or vendor [PhoneBox](https://github.com/ersinkoc/phonebox).

The required integration can be developed as an independent companion:

- Signal owns the Node/Relay and PhoneBox output adapter.
- A small declarative PhoneBox plugin renders a pushed value.
- PhoneBox remains an external dependency with a documented minimum supported version.
- No PhoneBox source code is copied into this repository and no upstream files are modified by the integration.

A fork would create a permanent merge/release burden and is not justified while the documented local agent API and webhook API are sufficient for a read-only companion. Reconsider only if a required capability cannot be supported through an upstream API or a narrowly scoped upstream contribution.

## The two directions

### PhoneBox to Signal (local input)

On a computer that runs PhoneBox Agent, the optional Signal adapter reads `GET /api/state` through loopback and extracts `pc` only. The current state envelope is broader and includes fields Signal must discard.

PhoneBox allows paired phones to use `/api/state` over Wi-Fi with their phone key. The webhook key is different and does not authorize that read path. Signal must not request or store the phone key; it reads locally instead.

### Signal to PhoneBox (local output)

The Relay publishes an allow-listed fleet summary to `POST /api/push/soptraz.signal.fleet` on the PhoneBox agent running on the same host. Local senders do not need the webhook key. The PhoneBox declarative plugin declares that exact pushed key and renders it. It does not fetch data, execute code or hold secrets.

Remote Nodes send only to Signal Relay with their own credentials. They never call the PhoneBox webhook endpoint directly and never receive its global webhook key.

## Why the PhoneBox plugin is not the companion

The current declarative plugin design is intentionally restricted: no `exec`, sidecars, HTTP/network requests or secrets. That is a good boundary. Signal's Node/Relay performs I/O and processing; the PhoneBox plugin is a presentation-only surface.

Planned tree once the bridge is implemented:

```text
integrations/phonebox/
├── plugin/
│   ├── plugin.json
│   ├── dashboard.html
│   ├── dashboard.css
│   ├── dashboard.js
│   └── locales/
├── examples/
└── README.md
```

## How our work will be visible in PhoneBox

PhoneBox's README has a **Community add-ons** section for independently maintained integrations. Its policy says add-ons are written and maintained by their authors; PhoneBox does not review or ship them.

The responsible path is:

1. Build the companion in this repository and publish a tagged release.
2. Provide a reproducible install, supported PhoneBox version, screenshots, privacy disclosure, and exact network/data-flow documentation.
3. Test the plugin and companion against the declared compatibility matrix.
4. Open a focused upstream issue asking the PhoneBox maintainer to review the proposed Community add-on entry.
5. If invited or accepted, contribute the small README listing change. The add-on remains maintained here.

We should not ask PhoneBox to list a placeholder that does not yet run. The upstream issue is a design discussion, not a claim that the add-on is complete.

## When an upstream change would be justified

If PhoneBox changes the local state shape or a stable machine-readable read interface is needed, first ask for a documented read-only export/extension surface. Prefer a narrow upstream API or reader contribution over a fork. The companion must fail closed on an unsupported version instead of parsing private implementation details indefinitely.
