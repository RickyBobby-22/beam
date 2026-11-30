# Beam

**Fast, self-hosted remote desktop & terminal hub in your browser.**  
No open ports, no VPN, no client app to install on the viewing device.

![Beam UI](docs/assets/beam-home.png)

## Why Beam?

- **Direct WebRTC streaming** — Video and audio go straight from your device to your browser over UDP (with optional Cloudflare TURN fallback). `beam-hub` only handles auth, device presence, and signaling.
- **Native C++20 `beam-engine`** — Direct DXGI → NVENC (or Windows Media Foundation HW/SW fallback) → WebRTC RTP + WASAPI/Opus audio, built for minimal glass-to-glass latency.
- **Tabbed browser workspace** — Switch between Windows desktops, Linux terminals, and consoles in one tab bar; fullscreen automatically transitions to an auto-hiding floating glass pill.
- **Linux server terminals built in** — Zero-dependency Go PTY agent + `xterm.js` in the browser, using your Linux `/bin/login` password as a second factor.
- **Zero-trust by default** — Protected by Cloudflare Access. Every device's `beam-agent` independently verifies the owner's Cloudflare Access JWT before accepting any command.
- **Opt-in PlayStation 5 Remote Play** — Optional Windows LAN bridge (`beam-ps5-bridge`, powered by `libchiaki` + `pion/webrtc`) with zero re-encoding, gamepad input, and Wake/Rest Mode. Completely hidden unless enabled in Settings.
- **Hash-pinned self-updates** — Agents update themselves and optional plugins directly from your hub with SHA-256 verification.

## Latency Benchmark (`beam-engine`)

Measured end-to-end click-to-pixel (`engine/bench/flip-target.html`, 30/30 samples, 3440×1440 on RTX 3080 → Firefox/Zen browser):

| Engine | Min | Median | Average | P95 |
|---|---:|---:|---:|---:|
| Sunshine + Moonlight Web | 54.0 ms | 98.0 ms | 90.7 ms | 144.0 ms |
| **Beam Engine (C++ DXGI → NVENC → RTP)** | 57.0 ms | **81.0 ms** | **81.1 ms** | **90.0 ms** |

*(NVENC encode time: ~3.9 ms at 3440×1440.)*

## Architecture

| Component | Directory | Language / Runtime | Role |
|---|---|---|---|
| **beam-hub** | `hub/` | Node.js ≥ 20 (zero deps) | Serves UI, verifies Cloudflare Access JWTs, manages device enrollment & agent tunnels, relays Linux shell WebSockets. |
| **beam-agent** | `agent/` | Go (stdlib only) | Runs on each Windows or Linux device. Maintains outbound WebSocket to `beam-hub`, verifies owner JWTs, supervises local plugins, serves Linux PTYs. |
| **beam-engine** | `engine/` | C++20 (`libdatachannel`, NVENC/MF, Opus) | Native low-latency desktop capture, H.264 encode, audio, multi-monitor, pointer lock, and clipboard sync. Windows production; Linux X11 experimental. |
| **beam-ps5-bridge** | `ps5-bridge/` | Go + `libchiaki` + `pion/webrtc` | Optional Windows LAN bridge for PS5 Remote Play. |
| **beam-setup** | `installer/` | Go (Win32 GUI, zero deps) | Native Windows installer (`BeamSetup.exe`) with UAC, auto-upgrade, Start Menu shortcut, and Add/Remove Programs uninstaller. |
| **Web UI** | `web/` | Vanilla HTML/CSS/JS | Elevated Liquid Glass workspace, zero frontend build framework. |
| **Installers** | `setup/` | PowerShell & Bash | One-line Linux `systemd` installer and optional PS5 bridge setup. |

## Quick Start (Self-Hosted)

### 1. Set up Cloudflare Tunnel & Access
Beam uses Cloudflare Access for authentication and Cloudflare Tunnel so you never expose a port.  
Follow [`docs/cloudflare-setup.md`](docs/cloudflare-setup.md) (~5 minutes).

### 2. Run `beam-hub` with Docker Compose

```bash
git clone https://github.com/RickyBobby-22/beam.git
cd beam
cp hub/deploy/beam-hub.env.example beam-hub.env
# Edit beam-hub.env with your BEAM_PUBLIC_URL, BEAM_ACCESS_TEAM, and BEAM_ACCESS_AUD
docker compose up -d --build
```

Or run directly with Node.js + systemd using [`hub/deploy/beam-hub.service`](hub/deploy/beam-hub.service):

```bash
bash hub/fetch-shell-static.sh
bash web/build.sh
bash setup/build.sh
(cd agent && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o ../hub/files/beam-agent.exe .)
(cd agent && CGO_ENABLED=0 GOOS=linux   GOARCH=amd64 go build -trimpath -ldflags "-s -w" -o ../hub/files/beam-agent-linux-amd64 .)
(cd agent && CGO_ENABLED=0 GOOS=linux   GOARCH=arm64 go build -trimpath -ldflags "-s -w" -o ../hub/files/beam-agent-linux-arm64 .)
(cd installer && CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o ../hub/files/BeamSetup.exe .)
```

### 3. Add your first device
Open your Beam URL in a browser → **Add a device**:
- **Windows PC:** Download **`BeamSetup.exe`**, run it on the PC (auto-fills from clipboard, or updates an existing install with no code), and confirm it in the browser.
- **Linux server:** Copy the one-time `curl | sudo sh` command, run it over SSH/console, and confirm.
- **PlayStation 5 (optional):** Enable **Console Remote Play (PS5)** in Settings (gear icon), then run `Beam PS5 Setup.cmd` on a Windows PC on the same LAN.

### Local development (no Cloudflare)
Set `BEAM_DEV_TRUST_EMAIL_HEADER=1` in the hub environment to trust an `X-Beam-Dev-Email` header. **Never enable this in production.**

## Documentation

- [Cloudflare Tunnel & Access Setup](docs/cloudflare-setup.md)
- [Architecture & Security Design](docs/v2-design.md)
- [Roadmap](docs/public-v1-roadmap.md)
- [Security Policy](SECURITY.md)
- [Contributing](CONTRIBUTING.md)
- [Third-Party Licenses](THIRD-PARTY-LICENSES.md)

## License

Beam is free software licensed under the [GNU Affero General Public License v3.0](LICENSE).  
If you modify Beam and run it for other users over a network, you must make your modified source code available under the AGPL-3.0.
