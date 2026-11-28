# Contributing to Beam

Contributions, bug reports, and pull requests are welcome!

## Areas Where Help Is Especially Welcome

- **Linux desktop streaming (`engine/src/linux_main.cpp`)** — Currently experimental (X11 `XGetImage` + FFmpeg + `XTest`). Wayland (`PipeWire` / `xdg-desktop-portal` + `libei`) and `VAAPI` / `NVENC` zero-copy capture PRs are very welcome.
- **macOS host support** — `ScreenCaptureKit` + `VideoToolbox` backend for `beam-engine`.
- **Browser compatibility & mobile UX** — Touch gestures, virtual keyboard ergonomics, and Safari/Firefox WebRTC quirks.

## Development Setup

### Hub & Web UI (Node.js ≥ 20)
```bash
bash web/build.sh
node --check hub/beam-hub.js web/beam.js
BEAM_DEV_TRUST_EMAIL_HEADER=1 BEAM_DATA=/tmp/beam-dev node hub/beam-hub.js
```

### `beam-agent` (Go ≥ 1.23)
```bash
cd agent
go vet ./...
go test -v -race ./...
```

### `beam-engine` (C++20)
```bash
BEAM_ENGINE_DEPS=./beam-engine-deps ./engine/fetch-deps.sh
# Follow the printed instructions for Windows (MinGW-w64) or Linux X11 builds.
```

### `beam-ps5-bridge` (Optional, Windows cross-compile)
Requires a Windows cross-compiled checkout of `chiaki-ng` (`libchiaki.a` + its static deps):
```bash
CHIAKI_SRC=/path/to/chiaki-ng ./ps5-bridge/build.sh
```

## Guidelines

- Keep `beam-hub` and `beam-agent` **zero external runtime dependencies** (Node.js stdlib and Go stdlib only).
- Never commit secrets, personal hostnames, or local `.env` files.
- All contributions are licensed under **AGPL-3.0** (matching `LICENSE`).
