# Security Policy

## Security Model

Beam is designed around defense in depth for self-hosted remote access:

1. **Cloudflare Access at the edge and on every device:** `beam-hub` validates Cloudflare Access JWTs on every browser request, and each device's `beam-agent` independently verifies the JWT signature (against Cloudflare's JWKS), audience, expiration, and owner email before forwarding any action.
2. **No inbound ports on target devices:** `beam-agent` initiates an outbound WebSocket to `beam-hub` using a per-device bearer token provisioned via a 15-minute one-time enrollment code + explicit owner confirmation.
3. **Localhost-only plugins with per-run tokens:** Local streaming processes (`beam-engine`, `beam-ps5-bridge`) bind strictly to `127.0.0.1` and authenticate local requests with an ephemeral per-run `BEAM_LOCAL_TOKEN`.
4. **Origin & CSP enforcement:** `beam-hub` enforces strict `Origin` checks on mutating endpoints and WebSocket upgrades (preventing CSWSH/CSRF) along with a restrictive `Content-Security-Policy`.
5. **Hash-pinned downloads & self-updates:** Agent installers, static third-party assets, self-updates, and optional plugins verify SHA-256 digests and fail closed on mismatch.
6. **Linux PTY second factor:** Headless Linux shell sessions launch `/bin/login` when running as root so local PAM credentials act as a second factor on top of Cloudflare Access.

## Reporting a Vulnerability

If you discover a security vulnerability in Beam, please **do not** open a public GitHub issue.

Instead, report it privately via **GitHub Security Advisories** ("Report a vulnerability" on the repository's Security tab). Please include:
- A description of the vulnerability and its potential impact.
- Steps to reproduce or a proof of concept.
- Any suggested fix or mitigation.

We will acknowledge receipt promptly and coordinate a fix and disclosure timeline with you.
