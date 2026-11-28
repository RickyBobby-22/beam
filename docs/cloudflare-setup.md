# Cloudflare Tunnel & Access Setup

Beam delegates user authentication to **Cloudflare Access** and exposes `beam-hub` through a **Cloudflare Tunnel** so you never open inbound firewall ports.

## 1. Create a Cloudflare Tunnel

1. Open the [Cloudflare Zero Trust dashboard](https://one.dash.cloudflare.com/) → **Networks → Tunnels → Create a tunnel** (`Cloudflared`).
2. Install `cloudflared` on your server (or pass `CLOUDFLARE_TUNNEL_TOKEN` to `docker compose --profile tunnel up -d`).
3. Add a **Public Hostname** route:
   - **Subdomain / Domain:** e.g. `beam.example.com`
   - **Service:** `http://127.0.0.1:8183` (or `http://beam-hub:8183` if running in Docker Compose)

## 2. Create Two Cloudflare Access Applications

### App 1: Protect the Beam Web UI & API
1. Go to **Access → Applications → Add an application → Self-hosted**.
2. **Application domain:** `beam.example.com` (path empty — covers the whole site).
3. **Policy:** Allow your identity provider (Google, GitHub, email OTP, etc.) and restrict to your users' email addresses.
4. Save and copy the **Application Audience (AUD) Tag** → this is `BEAM_ACCESS_AUD`.
5. Note your Zero Trust team name from `<team>.cloudflareaccess.com` → this is `BEAM_ACCESS_TEAM`.

### App 2: Bypass `/agent` for Device WebSockets & Enrollment
Devices authenticate to `/agent/*` using their own bearer tokens / one-time enrollment codes, not browser cookies.

1. Add a second **Self-hosted** application:
   - **Application domain:** `beam.example.com`
   - **Path:** `agent`
2. **Policy:** Action = **Bypass**, Include = **Everyone**.
3. Save.

*(If you also configure tunnel ingress rules in YAML, ensure `/agent/` does not require `originRequest.access`, while all other paths do.)*

## 3. Optional: Cloudflare Realtime TURN (for Symmetric NAT / Strict Firewalls)

Direct WebRTC works on most networks via STUN, but corporate Wi-Fi or CGNAT may require a TURN relay.

1. In the Cloudflare dashboard, go to **Calls → TURN App → Create**.
2. Copy the **TURN Token ID** (`BEAM_TURN_KEY_ID`) and **API Token** (`BEAM_TURN_TOKEN`) into your `beam-hub.env`.
3. Restart `beam-hub`. Beam will automatically mint short-lived TURN credentials for each session.
