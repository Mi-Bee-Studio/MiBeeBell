# Security Policy

## Supported versions

| Version | Supported |
|---|---|
| 0.2.x | ✅ |
| 0.1.x | ⚠️ upgrade recommended (no security fixes) |

Only the latest minor release receives security fixes. This is a small,
single-maintainer project: there is no paid support and no response SLA.

## Reporting a vulnerability

**Please do not open a public issue for security problems.**

1. Preferred: use GitHub's private vulnerability reporting
   (**Security → Advisories → Report a vulnerability** on this repository).
2. If that is unavailable, open a minimal public issue that only asks the
   maintainers for a private channel — do not include reproduction details,
   credentials, logs, or host information in it.

Please include: affected version/commit, deployment shape (bare binary /
Docker / NAS package), a minimal reproduction, and the impact you believe it
has. We will acknowledge as soon as we can and coordinate disclosure with you.

## Threat model (what we consider in scope)

MiBeeBell is a **single-admin, LAN-first appliance** that stores channel
credentials locally and ingests events over HTTP/MQTT. In scope:

- Authentication/authorization bypass on the admin API or SSE stream.
- Ingest-token guessing/replay that leads to event injection at scale.
- Secret disclosure: credentials, `crypto.key`, `enc:` values, masked values
  leaking their plaintext through API/logs/errors.
- Injection in the rule/silence expression engine (parser escape, panics).
- Denial of service that permanently silences alerting (queue exhaustion,
  cooldown/silence abuse, mesh claim hijack).
- Supply-chain issues in shipped binaries/images.

Out of scope (by design, documented behavior):

- Exposing the admin UI/API directly to the public internet without TLS and a
  reverse proxy — deploy it behind a VPN/tunnel/authenticated proxy.
- Anyone with the admin password or an ingest token being able to do what
  those credentials allow.
- Third-party channel platforms changing their APIs or policies.
- Misconfiguration of the AI providers you connect (keys you supply).

## Hardening checklist for operators

- Put the admin UI behind TLS (reverse proxy or NAS gateway) and restrict it
  to trusted networks.
- Use one ingest token per producer; rotate by deleting and re-creating.
- Set `crypto.key` (or `MIBEEBELL_KEY`) so channel credentials are encrypted
  at rest, and back it up separately from the database.
- Keep `ai.gates.*` off until shadow-mode statistics show the model is right
  for your traffic.
