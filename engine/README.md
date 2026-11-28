# beam-engine (Milestone 3 prototype)

Native C++20 capture → hardware encode → direct WebRTC engine for Beam.
Zero-copy GPU pipeline: **DXGI Desktop Duplication** (`ID3D11Texture2D`) → **NVENC** (`NV_ENC_TUNING_INFO_ULTRA_LOW_LATENCY`, zero B-frames, 1-frame VBV, `repeatSPSPPS`) → **`libdatachannel`** (H.264 RTP + RTCP PLI → instant IDR + unordered DataChannel for input).

## Quick benchmark (Windows PC with NVIDIA GPU)
1. Copy `beam-engine.exe`, `web/index.html`, and `bench/flip-target.html` to a folder on the Windows PC.
2. Run `beam-engine.exe --bind 0.0.0.0 --port 47810 --web web --fps 60 --bitrate 25`.
3. Open `bench/flip-target.html` fullscreen (`F11`) on the host PC.
4. From another machine's browser (or the same PC), open `http://<host-ip>:47810/`, click **Connect**, then click **Benchmark (30x)** to measure end-to-end click-to-pixel latency (min / median / avg / p95) alongside live NVENC encode time, DataChannel RTT, and browser decode time.

Compare directly against Sunshine + Moonlight Web using the same `bench/flip-target.html` target.

## Milestone 3 benchmark results (2026-11-28, 3440×1440 RTX 3080, Zen browser, 30/30 trials)
| Engine | Min | Median | Avg | P95 |
|---|---:|---:|---:|---:|
| Sunshine + Moonlight Web | 54.0 ms | 98.0 ms | 90.7 ms | 144.0 ms |
| **beam-engine (C++ DXGI → NVENC → RTP)** | 57.0 ms | **81.0 ms** | **81.1 ms** | **90.0 ms** |

- NVENC encode time at 3440×1440: **3.9 ms** (zero-copy D3D11 texture).
- Result: **17 ms lower median** and **54 ms lower P95** than Sunshine + Moonlight Web. **Go for Milestone 4.**

## Linux desktop (experimental)
`src/linux_main.cpp` provides an experimental Linux X11 desktop engine (`XGetImage` → FFmpeg `h264_nvenc` / `libx264` ultrafast zerolatency → `libdatachannel` WebRTC + `XTest` mouse/keyboard input), built with `BEAM_ENGINE_DEPS=... ./build-linux.sh`.

> [!NOTE]
> Linux desktop streaming is currently **experimental** (not yet hardware-tested on a physical Linux desktop). Contributions for PipeWire/Wayland capture, zero-copy VAAPI/DMA-BUF encoding, and PulseAudio/PipeWire audio are very welcome once the repo is public!
