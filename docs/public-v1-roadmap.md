# Beam public v1: architecture and roadmap

Agreed with the owner on 2026-11-28. Goal: **the fastest browser-based remote desktop**, self-hosted, one small
agent per device, everything behind Cloudflare Access. This builds on v2 (`docs/v2-design.md`); every v2 security
rule still applies.

## Decisions
| Topic | Decision |
|---|---|
| Hosting | Self-hosted only. No hosted service for now. |
| Sign-in | Cloudflare Access stays mandatory. No built-in accounts. |
| License | **AGPL-3.0** for the whole project, including the PS5 plugin (compatible with `libchiaki`). |
| Names | **Beam** (project), **beam-hub** (the server / router, today's `server/`), **beam-agent** (on each device). |
| Video engine | Our own native engine in **C++** replaces Sunshine + Moonlight Web **before** going public. |
| PS5 | An optional plugin that beam-agent downloads when needed. Windows only for v1. Consoles are hidden unless turned on. |
| Linux | Both: terminal (`shell`) for servers/LXCs and full desktop streaming. |
| Claim | "Fastest browser-based", backed by a published, repeatable latency benchmark. |

## Shape
```
browser ──HTTPS──> Cloudflare Access ──> cloudflared ──> beam-hub   (accounts, devices, signalling, TURN creds)
                                                             ▲
                                              outbound WSS   │
                                                         beam-agent (Go, every device)
                                                          │   auth, tunnel, capabilities, updates, plugin supervisor
                                     local IPC (ACL'd)    ├── beam-engine (C++): capture → GPU encode → WebRTC, input, audio
                                                          ├── shell: PTY over the agent WSS (no WebRTC)
                                                          └── beam-ps5 plugin (Go + libchiaki), on demand
browser <══════ WebRTC (direct, or Cloudflare TURN) ══════> beam-engine / beam-ps5
```
- **beam-agent stays the front door.** It verifies the Access JWT and device ownership (v2 rules 4–5), then gives the
  engine a single-use session ticket. The engine never makes access decisions itself and only accepts input on a
  DataChannel tied to an approved ticket.
- **Capabilities:** each agent reports what it offers: `desktop`, `shell`, `ps5`. The UI shows only those.
- **Plugins** (the engine on Linux/Windows, PS5) are downloaded from beam-hub, pinned by version and SHA-256, and
  stored readable by SYSTEM/root only. The same mechanism handles agent self-updates.

## beam-engine (C++)
Where the speed comes from (all of these, not the language):
- Zero-copy: the captured GPU texture goes straight into the hardware encoder, with no CPU readback.
- Low-latency encoding: no B-frames, minimal or no lookahead, intra-refresh, instant recovery on PLI/FIR.
- Encode when the screen changes, not on a fixed timer; the encoded frame is sent as soon as it's ready.
- One process from capture to network: no localhost RTP hop, no repackaging step.
- Our own player: `playoutDelayHint = 0` and a minimal jitter buffer; try a WebCodecs path for the lowest latency.
- The stream resolution follows the tab size (dynamic resize).

Building blocks: Windows capture via DXGI Desktop Duplication / Windows.Graphics.Capture; encoding via NVENC
(fast path) and Media Foundation hardware encoders (AMD/Intel), plus a software fallback for GPU-less VMs; audio
via WASAPI loopback; input via SendInput (scancodes, relative mouse); WebRTC via `libdatachannel`. Linux: PipeWire
(Wayland) / X11 capture, VAAPI / NVENC.

Safety (C++ running as SYSTEM, taking input from the network): small, separate parsers for input messages; run
fuzzing plus ASan/UBSan in CI; no file/exec features in the engine.

## Milestones
| # | Milestone | Done when |
|---|---|---|
| 0 | **Foundations** | `server/` → `hub/` (beam-hub), capability model in agent + hub, AGPL `LICENSE`, personal deployment details moved out of the repo. |
| 1 | **Tabbed workspace** | Devices home + session tabs that stay connected in the background, fullscreen toggle. Works with today's Moonlight backend. |
| 2 | **Linux shell** | Linux beam-agent + `curl \| sudo sh` systemd installer, PTY over the WSS into an `xterm.js` tab, real login prompt (the OS password stays the second factor). Tested on Proxmox LXCs. |
| 3 | **Engine prototype + benchmark (go/no-go)** | Windows DXGI → NVENC → libdatachannel → our player on an NVIDIA PC. Repeatable click-to-screen benchmark compared with Sunshine + Moonlight Web. Continue only if it's at least as fast. |
| 4 | **Engine hardening (Windows)** | Works through the lock screen and UAC (SYSTEM service, switching desktops), AMD/Intel/software encoders (no-GPU VM test), audio, keyboard layouts, relative mouse, clipboard, multi-monitor, dynamic resize. |
| 5 | **Plugins + updates** | Agent downloads and supervises hash-pinned plugins and updates itself. |
| 6 | **PS5 plugin** | ps5-bridge becomes a plugin. "Consoles" switch (off by default), Add PS5 wizard: import from chiaki-ng **or** pair directly (IP + PSN account ID + PIN). |
| 7 | **Linux desktop (experimental)** | Experimental X11 + FFmpeg (`h264_nvenc` / `libx264`) + XTest engine (`engine/src/linux_main.cpp`). PipeWire/Wayland & VAAPI welcome as community PRs. |
| 8 | **Release** | Sunshine/Moonlight code removed, Docker + compose + systemd unit for beam-hub, Cloudflare Tunnel/Access guide, CI builds (agent win/linux, engine, PS5 plugin, image), published benchmark, `SECURITY.md`, `CONTRIBUTING.md` + DCO, README with screenshots, repo made public. |

The current Sunshine + Moonlight Web setup keeps working (and stays the owner's daily driver) until milestone 4 passes.

## Open questions
- Gamepads on Windows: ViGEmBus is retired; we need another virtual controller route (or keyboard/mouse only in v1).
- HDR / AV1 in v1 or later.
- Whether to require a DCO sign-off only, or a CLA (a CLA keeps the option to relicense later).
