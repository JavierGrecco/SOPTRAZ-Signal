# Security Policy

SOPTRAZ Signal is in early development. Do not deploy it as a security boundary or fleet-management service until a production release and its security review are published.

## Reporting a vulnerability

Please use GitHub's private vulnerability reporting for this repository if it is enabled. If it is not available, contact the repository owner privately rather than publishing exploit details in an issue.

## Security-sensitive areas

- per-node credential issuance, rotation and revocation;
- TLS validation and Relay ingress;
- JSON parsing, payload limits and replay protection;
- PhoneBox local API allow-listing and data minimization;
- diagnostic evidence import and privacy redaction;
- plugin package integrity and PhoneBox compatibility.

Security review, tests and documented mitigations are required before a public multi-machine release.
