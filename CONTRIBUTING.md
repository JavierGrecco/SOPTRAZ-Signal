# Contributing

Thanks for helping with SOPTRAZ Signal. The project prioritizes correctness, explainability, privacy and compatibility over the number of integrations.

## Before proposing a change

- Read [Architecture](docs/ARCHITECTURE.md), [Integration contracts](docs/INTEGRATIONS.md), [Correlation model](docs/CORRELATION.md) and [Security](docs/SECURITY.md).
- Check whether the upstream source already exposes the required data.
- Do not duplicate a collector simply to make an integration easier.
- Do not rely on undocumented fields without a pinned compatibility test and an upstream discussion.

## Required properties

Every new source adapter must declare:

- source product, component and supported versions;
- adapter version and measurement path;
- collector family and independence group;
- metric names, units, scope and sampling/window semantics;
- platform support and permission requirements;
- availability, coverage, known limitations and privacy exclusions;
- payload, rate, timeout and retention limits.

Unknown source independence must remain explicit. No adapter may label its own readings as corroborated.

## Code quality

Before submitting:

```sh
gofmt -w .
go test ./...
go vet ./...
```

Add fixtures for successful, partial, unsupported, malformed, stale and contradictory data. Sanitize fixtures before committing them. Tests must not depend on live PhoneBox agents, production devices, credentials or network services.

## Security reports

Do not file exploitable vulnerabilities in public issues. Follow the repository security policy once a private reporting channel is published.
