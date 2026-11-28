// Beam bridge: loaded in Moonlight Web's stream.html (in <head>, before stream.js).
// When the stream page runs inside Beam's session frame, it hides Moonlight's own controls and gives Beam
// a small API (window.beamBridge) plus events (postMessage to the parent). Outside Beam it does nothing.
(() => {
    let embedded = false;
    try { embedded = window.top !== window && window.parent.location.origin === location.origin && !!window.parent.__beam; } catch { }
    if (!embedded) return;
    window.__beamEmbedded = true; // lets other scripts on the stream page know Beam is in charge
    document.documentElement.classList.add("beam-embedded");

    const sessionId = new URLSearchParams(location.search).get("beamSession") || "";
    const post = (type, data = {}) => { try { window.parent.postMessage({ beam: 1, sessionId, type, ...data }, location.origin); } catch { } };

    // Keep the WebRTC connections Moonlight creates, so Beam can read real network stats.
    const peers = [];
    const NativePC = window.RTCPeerConnection;
    if (NativePC) {
        const Wrapped = function (...args) { const pc = new NativePC(...args); peers.push(pc); return pc; };
        Wrapped.prototype = NativePC.prototype;
        Object.setPrototypeOf(Wrapped, NativePC);
        window.RTCPeerConnection = Wrapped;
    }

    const css = `
html.beam-embedded #sidebar-root{display:none!important}
html.beam-embedded .video-stats{display:none!important}
html.beam-embedded .cbp-root .cbp-fab{display:none!important}
html.beam-embedded .cbp-root{position:fixed!important;top:62px!important;left:50%!important;right:auto!important;bottom:auto!important;transform:translateX(-50%);z-index:2147483001}
html.beam-embedded .cbp-root .cbp-drawer{position:static!important}
`;
    const addStyle = () => { const s = document.createElement("style"); s.textContent = css; document.head.appendChild(s); };
    if (document.head) addStyle(); else document.addEventListener("DOMContentLoaded", addStyle);

    // Moonlight's sidebar buttons, in the order stream.ts creates them.
    const MW = { sendKeycode: 0, lockMouse: 1, keyboard: 2, fullscreen: 3, stats: 4, exit: 5 };
    const clickMw = i => { const b = document.querySelectorAll(".sidebar-stream-buttons > button")[i]; if (b) b.click(); };

    // Fullscreen belongs to Beam's page (so Beam's toolbar stays visible): route Moonlight's requests there.
    function hookApp(app) {
        const top = window.parent.__beam;
        app.requestFullscreen = async () => { await top.enterFullscreen(); try { await window.top.navigator.keyboard?.lock?.(); } catch { } };
        app.exitFullscreen = async () => { await top.exitFullscreen(); };
        app.isFullscreen = () => !!window.parent.document.fullscreenElement;
    }

    // Watch the stream's progress and pass it to Beam.
    let hooked = false, listening = false;
    const poll = setInterval(() => {
        const app = window.app;
        if (!app) return;
        if (!hooked) { hooked = true; hookApp(app); post("app-ready"); }
        const stream = app.getStream?.();
        if (stream && !listening && stream.addInfoListener) {
            listening = true;
            stream.addInfoListener(ev => {
                const d = ev.detail || {};
                if (d.type === "addDebugLine") {
                    const t = d.additional?.type;
                    post("log", { line: String(d.line || ""), level: t || "" });
                } else if (d.type === "app") { post("app", { appName: d.appName }); watchFirstFrame(); }
                else if (d.type === "connectionComplete") { post("connected"); watchFirstFrame(); }
                else if (d.type === "videoReady") videoSeen();
                else if (d.type === "streamEnded") post("ended", { graceful: !!d.graceful, message: d.message || "" });
            });
            clearInterval(poll);
        }
    }, 50);

    // Moonlight doesn't always report "videoReady", so also watch for the first decoded frame ourselves.
    let sawVideo = false, frameWatch = null;
    function videoSeen() { if (sawVideo) return; sawVideo = true; clearInterval(frameWatch); post("video"); }
    function watchFirstFrame() {
        if (frameWatch) return;
        const t0 = performance.now();
        frameWatch = setInterval(() => {
            const v = document.querySelector("#root video");
            if (v && v.videoWidth > 0 && (v.currentTime > 0 || v.readyState >= 2)) return videoSeen();
            const c = document.querySelector("#root canvas");
            if (c && c.width > 0 && performance.now() - t0 > 1500) return videoSeen();
            if (performance.now() - t0 > 15000) videoSeen(); // 15 s: show it anyway, Moonlight shows its own errors
        }, 200);
    }

    // ---- stats ----
    let last = null;
    async function stats() {
        const out = { transport: peers.length ? "webrtc" : "websocket" };
        const pc = peers.filter(p => p.connectionState !== "closed").pop();
        if (pc) {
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
                    out.framesDecoded = inVideo.framesDecoded; out.framesDropped = inVideo.framesDropped;
                    out.packetsLost = inVideo.packetsLost; out.packetsReceived = inVideo.packetsReceived;
                    out.width = inVideo.frameWidth; out.height = inVideo.frameHeight;
                    if (last && inVideo.bytesReceived != null) {
                        const dt = (now - last.t) / 1000;
                        if (dt > 0) out.mbps = (inVideo.bytesReceived - last.bytes) * 8 / dt / 1e6;
                        const df = inVideo.framesDecoded - last.frames;
                        if (df > 0 && inVideo.totalDecodeTime != null) out.decodeMs = (inVideo.totalDecodeTime - last.decode) / df * 1000;
                    }
                    last = { t: now, bytes: inVideo.bytesReceived, frames: inVideo.framesDecoded, decode: inVideo.totalDecodeTime || 0 };
                }
                if (codec?.mimeType) out.codec = codec.mimeType.replace(/^video\//, "");
            } catch { }
        } else {
            // WebSocket transport: use Moonlight's own counters.
            const s = window.app?.getStream?.()?.getStats?.();
            if (s) {
                if (!s.isEnabled()) s.setEnabled(true);
                const d = s.getCurrentStats();
                const t = d.transport || {}, v = d.video || {};
                if (t.relayToClientRttMs != null) out.rttMs = Number(t.relayToClientRttMs) + Number(t.hostToRelayRttMs || 0);
                out.route = "tunnel"; out.protocol = "TCP";
                for (const k in v) if (/fps/i.test(k) && typeof v[k] === "number") out.fps = v[k];
                if (d.videoPipeline) out.codec = String(d.videoPipeline);
            }
        }
        return out;
    }

    // ---- a still of the stream for Beam's preview card ----
    function snapshot() {
        const src = document.querySelector("#root video") || document.querySelector("#root canvas");
        if (!src) return null;
        const w = src.videoWidth || src.width, h = src.videoHeight || src.height;
        if (!w || !h) return null;
        const c = document.createElement("canvas");
        c.width = 640; c.height = Math.round(640 * h / w);
        try { c.getContext("2d").drawImage(src, 0, 0, c.width, c.height); return c.toDataURL("image/jpeg", .72); } catch { return null; }
    }

    // ---- keys ----
    function sendCombo(combo) {
        const mods = { ctrlKey: false, altKey: false, shiftKey: false, metaKey: false };
        const modOf = code => code.startsWith("Control") ? "ctrlKey" : code.startsWith("Alt") ? "altKey" : code.startsWith("Shift") ? "shiftKey" : code.startsWith("Meta") ? "metaKey" : null;
        const fire = (type, [code, key]) => document.dispatchEvent(new KeyboardEvent(type, { code, key, bubbles: true, cancelable: true, ...mods }));
        for (const k of combo) { const m = modOf(k[0]); if (m) mods[m] = true; fire("keydown", k); }
        for (const k of [...combo].reverse()) { fire("keyup", k); const m = modOf(k[0]); if (m) mods[m] = false; }
    }

    window.beamBridge = {
        stats, snapshot, sendCombo,
        otherKey: () => clickMw(MW.sendKeycode),
        lockMouse: () => clickMw(MW.lockMouse),
        screenKeyboard: () => clickMw(MW.keyboard),
        hasClipboard: () => !!document.querySelector(".cbp-root"),
        toggleClipboard: () => { const fab = document.querySelector(".cbp-root .cbp-fab"); if (fab) fab.click(); return !!document.querySelector(".cbp-root.cbp-open"); },
        clipboardOpen: () => !!document.querySelector(".cbp-root.cbp-open"),
        clipboardSync: () => document.querySelector(".cbp-root .cbp-fab")?.dataset.sync || "",
        focus: () => { (document.getElementById("input") || document.body).focus?.(); },
        async stop() { try { await window.app?.getStream?.()?.stop?.(); } catch { } },
    };
})();
