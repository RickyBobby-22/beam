# Third-Party Licenses

Beam is licensed under the [GNU Affero General Public License v3.0](LICENSE).
It builds upon or bundles the following open-source projects:

| Component | Used in | License | Upstream |
|---|---|---|---|
| **Phosphor Icons** | `web/` (embedded SVG symbols) | MIT | https://github.com/phosphor-icons/core |
| **Inter / Inter Tight** | `web/` (UI typography) | SIL OFL 1.1 | https://github.com/rsms/inter |
| **xterm.js** & **@xterm/addon-fit** | `hub/shell-static/` (browser terminal) | MIT | https://github.com/xtermjs/xterm.js |
| **libdatachannel** (v0.22.6) | `engine/` (WebRTC / RTP / DataChannel) | MPL-2.0 | https://github.com/paullouisageneau/libdatachannel |
| **MbedTLS** (3.6.2) | `engine/` (DTLS-SRTP) | Apache-2.0 | https://github.com/Mbed-TLS/mbedtls |
| **libopus** (1.5.2) | `engine/` (audio encoding) | BSD-3-Clause | https://github.com/xiph/opus |
| **nv-codec-headers** | `engine/` (NVENC API headers) | MIT | https://github.com/FFmpeg/nv-codec-headers |
| **FFmpeg** (`libavcodec`, `libavutil`, `libswscale`) | `engine/` (experimental Linux X11 backend) | LGPL-2.1+ / GPL | https://ffmpeg.org |
| **chiaki-ng / libchiaki** | `ps5-bridge/` (optional PS5 Remote Play) | AGPL-3.0 | https://github.com/streetpea/chiaki-ng |
| **pion/webrtc** | `ps5-bridge/` (WebRTC bridge) | MIT | https://github.com/pion/webrtc |
| **Sunshine** (downloaded on demand by Windows setup) | Windows host (legacy fallback) | GPL-3.0 | https://github.com/LizardByte/Sunshine |
| **Moonlight Web** (downloaded on demand) | `hub/moonlight-static/` (legacy fallback) | MIT | https://github.com/MrCreativ3001/moonlight-web-stream |

All licenses listed above are compatible with Beam's AGPL-3.0 distribution.
