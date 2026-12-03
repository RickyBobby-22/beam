// Beam PS5 WebRTC player: talks to the PS5 bridge on the host PC via /d/<device>/api/ps5/*,
// renders H.264 video + Opus audio, and streams HTML5 Gamepad + keyboard inputs over a WebRTC DataChannel.
(() => {
    "use strict";
    const qs = new URLSearchParams(location.search);
    const sessionId = qs.get("beamSession") || "";
    const prefix = (window.__CONFIG_JS__ && window.__CONFIG_JS__.path_prefix) || location.pathname.replace(/\/[^/]*$/, "");
    const apiBase = prefix + "/api/ps5";
    const post = (type, data = {}) => {
        try { if (window.parent !== window) window.parent.postMessage({ beam: 1, sessionId, type, ...data }, location.origin); } catch { }
    };
    const log = (line, level = "") => post("log", { line, level });

    const vid = document.getElementById("vid");
    const unmuteBtn = document.getElementById("unmute");
    const padHint = document.getElementById("pad-hint");

    // ChiakiControllerButton bitflags (from chiaki/controller.h)
    const BTN = {
        CROSS: 1 << 0,
        MOON: 1 << 1,      // Circle
        BOX: 1 << 2,       // Square
        PYRAMID: 1 << 3,   // Triangle
        DPAD_LEFT: 1 << 4,
        DPAD_RIGHT: 1 << 5,
        DPAD_UP: 1 << 6,
        DPAD_DOWN: 1 << 7,
        L1: 1 << 8,
        R1: 1 << 9,
        L3: 1 << 10,
        R3: 1 << 11,
        OPTIONS: 1 << 12,
        SHARE: 1 << 13,    // Create
        TOUCHPAD: 1 << 14,
        PS: 1 << 15,
    };

    let pc = null, dc = null, bridgeSessionId = null, stopped = false, sawVideo = false;
    let pollRaf = null, lastStatsSample = null;
    const keyButtons = new Set();
    let overrideMask = 0;

    function showHint(text) {
        padHint.textContent = text;
        padHint.classList.add("show");
        clearTimeout(showHint._t);
        showHint._t = setTimeout(() => padHint.classList.remove("show"), 3000);
    }

    async function apiJSON(path, opts = {}) {
        const init = { method: opts.method || "GET", credentials: "include", headers: {} };
        if (opts.body !== undefined) {
            init.headers["Content-Type"] = "application/json";
            init.body = JSON.stringify(opts.body);
        }
        const r = await fetch(apiBase + path, init);
        const text = await r.text();
        let data = {};
        try { data = JSON.parse(text); } catch { }
        if (!r.ok) throw new Error(data.error || text || ("HTTP " + r.status));
        return data;
    }

    function waitIceGathering(peer, timeoutMs = 2500) {
        if (peer.iceGatheringState === "complete") return Promise.resolve();
        return new Promise(resolve => {
            const done = () => { clearTimeout(t); peer.removeEventListener("icegatheringstatechange", onChange); resolve(); };
            const onChange = () => { if (peer.iceGatheringState === "complete") done(); };
            const t = setTimeout(done, timeoutMs);
            peer.addEventListener("icegatheringstatechange", onChange);
        });
    }

    // ---- Controller encoding (20-byte binary packet matching beam-ps5-bridge) ----
    const pkt = new ArrayBuffer(20);
    const pktView = new DataView(pkt);
    let lastSig = "";
    let lastSentAt = 0;

    function clampAxis(v) {
        const n = Math.max(-1, Math.min(1, v || 0));
        return Math.round(n < 0 ? n * 32768 : n * 32767);
    }
    function deadzone(v, dz = 0.06) { return Math.abs(v) < dz ? 0 : v; }

    function readGamepadState() {
        let buttons = overrideMask;
        let l2 = 0, r2 = 0, lx = 0, ly = 0, rx = 0, ry = 0;

        // Keyboard fallback (WASD/arrows + Enter/Esc/Space/Tab/Backspace)
        if (keyButtons.has("ArrowUp") || keyButtons.has("KeyW")) buttons |= BTN.DPAD_UP;
        if (keyButtons.has("ArrowDown") || keyButtons.has("KeyS")) buttons |= BTN.DPAD_DOWN;
        if (keyButtons.has("ArrowLeft") || keyButtons.has("KeyA")) buttons |= BTN.DPAD_LEFT;
        if (keyButtons.has("ArrowRight") || keyButtons.has("KeyD")) buttons |= BTN.DPAD_RIGHT;
        if (keyButtons.has("Enter") || keyButtons.has("Space")) buttons |= BTN.CROSS;
        if (keyButtons.has("Escape") || keyButtons.has("KeyC")) buttons |= BTN.MOON;
        if (keyButtons.has("KeyE") || keyButtons.has("KeyX")) buttons |= BTN.BOX;
        if (keyButtons.has("KeyR") || keyButtons.has("KeyY")) buttons |= BTN.PYRAMID;
        if (keyButtons.has("KeyQ")) buttons |= BTN.L1;
        if (keyButtons.has("KeyF")) buttons |= BTN.R1;
        if (keyButtons.has("Tab")) buttons |= BTN.TOUCHPAD;
        if (keyButtons.has("Backspace")) buttons |= BTN.PS;
        if (keyButtons.has("KeyO")) buttons |= BTN.OPTIONS;

        // Standard HTML5 Gamepad API mapping
        const pads = navigator.getGamepads ? navigator.getGamepads() : [];
        let gp = null;
        for (const p of pads) { if (p && p.connected) { gp = p; break; } }
        if (gp) {
            const b = i => !!(gp.buttons[i] && gp.buttons[i].pressed);
            const v = i => (gp.buttons[i] ? gp.buttons[i].value : 0);
            if (b(0)) buttons |= BTN.CROSS;
            if (b(1)) buttons |= BTN.MOON;
            if (b(2)) buttons |= BTN.BOX;
            if (b(3)) buttons |= BTN.PYRAMID;
            if (b(4)) buttons |= BTN.L1;
            if (b(5)) buttons |= BTN.R1;
            l2 = Math.max(l2, Math.round(v(6) * 255));
            r2 = Math.max(r2, Math.round(v(7) * 255));
            if (b(8)) buttons |= BTN.SHARE;
            if (b(9)) buttons |= BTN.OPTIONS;
            if (b(10)) buttons |= BTN.L3;
            if (b(11)) buttons |= BTN.R3;
            if (b(12)) buttons |= BTN.DPAD_UP;
            if (b(13)) buttons |= BTN.DPAD_DOWN;
            if (b(14)) buttons |= BTN.DPAD_LEFT;
            if (b(15)) buttons |= BTN.DPAD_RIGHT;
            if (b(16)) buttons |= BTN.PS;
            if (b(17)) buttons |= BTN.TOUCHPAD;
            lx = clampAxis(deadzone(gp.axes[0] || 0));
            ly = clampAxis(deadzone(gp.axes[1] || 0));
            rx = clampAxis(deadzone(gp.axes[2] || 0));
            ry = clampAxis(deadzone(gp.axes[3] || 0));
        }

        return { buttons, l2, r2, lx, ly, rx, ry };
    }

    function sendControllerFrame(force = false) {
        if (!dc || dc.readyState !== "open") return;
        const s = readGamepadState();
        const sig = `${s.buttons},${s.l2},${s.r2},${s.lx},${s.ly},${s.rx},${s.ry}`;
        const now = performance.now();
        if (!force && sig === lastSig && now - lastSentAt < 100) return;
        lastSig = sig;
        lastSentAt = now;
        pktView.setUint8(0, 1);
        pktView.setUint32(1, s.buttons >>> 0, true);
        pktView.setUint8(5, s.l2 & 0xff);
        pktView.setUint8(6, s.r2 & 0xff);
        pktView.setInt16(7, s.lx, true);
        pktView.setInt16(9, s.ly, true);
        pktView.setInt16(11, s.rx, true);
        pktView.setInt16(13, s.ry, true);
        pktView.setUint8(15, 0);
        pktView.setUint16(16, 0, true);
        pktView.setUint16(18, 0, true);
        try { dc.send(pkt); } catch { }
    }

    function startInputLoop() {
        const loop = () => {
            if (stopped) return;
            sendControllerFrame(false);
            pollRaf = requestAnimationFrame(loop);
        };
        pollRaf = requestAnimationFrame(loop);
    }

    function pulseButton(mask, ms = 140) {
        overrideMask |= mask;
        sendControllerFrame(true);
        setTimeout(() => {
            overrideMask &= ~mask;
            sendControllerFrame(true);
        }, ms);
    }

    window.addEventListener("keydown", e => {
        if (e.code === "Tab" || e.code === "Space" || e.code.startsWith("Arrow")) e.preventDefault();
        keyButtons.add(e.code);
        sendControllerFrame(true);
    });
    window.addEventListener("keyup", e => {
        keyButtons.delete(e.code);
        sendControllerFrame(true);
    });
    window.addEventListener("blur", () => {
        keyButtons.clear();
        overrideMask = 0;
        sendControllerFrame(true);
    });
    window.addEventListener("gamepadconnected", e => showHint(`Controller connected: ${e.gamepad.id.slice(0, 40)}`));
    window.addEventListener("gamepaddisconnected", () => showHint("Controller disconnected"));

    unmuteBtn.addEventListener("click", () => {
        vid.muted = false;
        vid.play().catch(() => { });
        unmuteBtn.hidden = true;
    });

    async function start() {
        post("app-ready");
        const res = qs.get("videoSize") || "1080p";
        const height = res === "720p" ? 720 : 1080;
        const width = res === "720p" ? 1280 : 1920;
        const fps = Number(qs.get("fps") || 60) === 30 ? 30 : 60;
        const bitrate = Number(qs.get("bitrate") || 15000);

        try {
            log("Fetching ICE servers…");
            let iceServers = [{ urls: ["stun:stun.cloudflare.com:3478"] }];
            try {
                const ice = await apiJSON("/ice");
                if (Array.isArray(ice.iceServers) && ice.iceServers.length) iceServers = ice.iceServers;
            } catch (e) { log("Using default STUN (" + e.message + ")"); }

            pc = new RTCPeerConnection({ iceServers });
            pc.addTransceiver("video", { direction: "recvonly" });
            pc.addTransceiver("audio", { direction: "recvonly" });
            dc = pc.createDataChannel("input", { ordered: false, maxRetransmits: 0 });
            dc.binaryType = "arraybuffer";
            dc.onopen = () => { sendControllerFrame(true); startInputLoop(); };

            const stream = new MediaStream();
            vid.srcObject = stream;
            pc.ontrack = ev => {
                stream.addTrack(ev.track);
                vid.play().catch(() => {
                    vid.muted = true;
                    vid.play().catch(() => { });
                    unmuteBtn.hidden = false;
                });
            };
            pc.onconnectionstatechange = () => {
                if (!pc || stopped) return;
                if (pc.connectionState === "connected") {
                    post("connected");
                } else if (pc.connectionState === "failed" || pc.connectionState === "disconnected" || pc.connectionState === "closed") {
                    if (!stopped) post("ended", { graceful: false, message: "WebRTC connection " + pc.connectionState });
                }
            };

            vid.addEventListener("loadeddata", onVideoReady);
            vid.addEventListener("playing", onVideoReady);

            const offer = await pc.createOffer();
            await pc.setLocalDescription(offer);
            await waitIceGathering(pc, 2500);

            post("app", { appName: "PlayStation 5" });
            log("Waking PS5 & starting Remote Play session…");
            const ans = await apiJSON("/webrtc", {
                method: "POST",
                body: {
                    sdp: pc.localDescription.sdp,
                    type: pc.localDescription.type,
                    width, height, fps, bitrate,
                    wake: true,
                },
            });
            bridgeSessionId = ans.sessionId || null;
            log("Negotiating WebRTC link…");
            await pc.setRemoteDescription({ type: ans.type || "answer", sdp: ans.sdp });
        } catch (e) {
            log(e.message || String(e), "fatal");
        }
    }

    function onVideoReady() {
        if (sawVideo || vid.videoWidth === 0) return;
        sawVideo = true;
        post("video");
        const pads = navigator.getGamepads ? [...navigator.getGamepads()].filter(Boolean) : [];
        if (pads.length) showHint("Controller ready");
        else showHint("Connect a controller, or use Arrows + Enter/Esc");
    }

    async function stats() {
        const out = { transport: "webrtc" };
        if (!pc) return out;
        try {
            const rep = await pc.getStats();
            let pair = null, inVideo = null, codec = null;
            const byId = new Map();
            rep.forEach(v => {
                byId.set(v.id, v);
                if (v.type === "candidate-pair" && (v.nominated || v.selected) && v.state === "succeeded") pair = v;
                if (v.type === "inbound-rtp" && v.kind === "video") inVideo = v;
            });
            if (inVideo?.codecId) codec = byId.get(inVideo.codecId);
            const now = performance.now();
            if (pair) {
                if (pair.currentRoundTripTime != null) out.rttMs = pair.currentRoundTripTime * 1000;
                const lc = byId.get(pair.localCandidateId), rc = byId.get(pair.remoteCandidateId);
                out.route = (lc?.candidateType === "relay" || rc?.candidateType === "relay") ? "relay" : (lc?.candidateType || "direct");
                out.protocol = (lc?.relayProtocol || lc?.protocol || "udp").toUpperCase();
            }
            if (inVideo) {
                out.fps = inVideo.framesPerSecond ?? null;
                out.framesDecoded = inVideo.framesDecoded;
                out.framesDropped = inVideo.framesDropped;
                out.packetsLost = inVideo.packetsLost;
                out.packetsReceived = inVideo.packetsReceived;
                out.width = inVideo.frameWidth;
                out.height = inVideo.frameHeight;
                if (lastStatsSample && inVideo.bytesReceived != null) {
                    const dt = (now - lastStatsSample.t) / 1000;
                    if (dt > 0) out.mbps = (inVideo.bytesReceived - lastStatsSample.bytes) * 8 / dt / 1e6;
                    const df = (inVideo.framesDecoded || 0) - (lastStatsSample.frames || 0);
                    if (df > 0 && inVideo.totalDecodeTime != null) out.decodeMs = (inVideo.totalDecodeTime - lastStatsSample.decode) / df * 1000;
                }
                lastStatsSample = { t: now, bytes: inVideo.bytesReceived, frames: inVideo.framesDecoded, decode: inVideo.totalDecodeTime || 0 };
            }
            if (codec?.mimeType) out.codec = codec.mimeType.replace(/^video\//, "");
        } catch { }
        return out;
    }

    function snapshot() {
        if (!vid || !vid.videoWidth || !vid.videoHeight) return null;
        const c = document.createElement("canvas");
        c.width = 640;
        c.height = Math.round(640 * vid.videoHeight / vid.videoWidth);
        try { c.getContext("2d").drawImage(vid, 0, 0, c.width, c.height); return c.toDataURL("image/jpeg", 0.72); } catch { return null; }
    }

    async function stop() {
        stopped = true;
        if (pollRaf) cancelAnimationFrame(pollRaf);
        if (bridgeSessionId) {
            try { await apiJSON("/stop", { method: "POST", body: { sessionId: bridgeSessionId } }); } catch { }
            bridgeSessionId = null;
        }
        try { dc && dc.close(); } catch { }
        try { pc && pc.close(); } catch { }
        pc = null; dc = null;
    }

    window.addEventListener("beforeunload", () => {
        if (bridgeSessionId) {
            try { navigator.sendBeacon(apiBase + "/stop", JSON.stringify({ sessionId: bridgeSessionId })); } catch { }
        }
    });

    let lastTopEdge = 0, nearTop = false;
    const onTopEdgeMove = e => {
        if (!e.buttons && e.clientY <= 16) {
            nearTop = true;
            const now = performance.now();
            if (now - lastTopEdge > 150) { lastTopEdge = now; post("top-edge"); }
        } else if (nearTop && e.clientY > 100) {
            nearTop = false;
            post("top-leave");
        }
    };
    window.addEventListener("pointermove", onTopEdgeMove, { passive: true });
    window.addEventListener("mousemove", onTopEdgeMove, { passive: true });
    window.addEventListener("keydown", e => {
        if (e.ctrlKey && e.altKey && e.shiftKey && e.code === "KeyB") { e.preventDefault(); post("toggle-bar"); }
    });

    window.beamBridge = {
        stats,
        snapshot,
        stop,
        focus: () => { try { window.focus(); } catch { } },
        sendCombo: () => { },
        psButton: () => pulseButton(BTN.PS),
        psHold: () => pulseButton(BTN.PS, 900),
        touchpad: () => pulseButton(BTN.TOUCHPAD),
        options: () => pulseButton(BTN.OPTIONS),
        create: () => pulseButton(BTN.SHARE),
        sleep: async () => {
            try { await apiJSON("/sleep", { method: "POST" }); } catch { }
            await stop();
            post("ended", { graceful: true, message: "PS5 entered Rest Mode" });
        },
        hasClipboard: () => false,
        clipboardOpen: () => false,
        toggleClipboard: () => false,
        clipboardSync: () => "",
    };

    start();
})();
