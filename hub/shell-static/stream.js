(() => {
    "use strict";
    const qs = new URLSearchParams(location.search);
    const sessionId = qs.get("beamSession") || "";
    const post = (type, data = {}) => {
        try { if (window.parent !== window) window.parent.postMessage({ beam: 1, sessionId, type, ...data }, location.origin); } catch { }
    };

    const term = new Terminal({
        cursorBlink: true,
        fontFamily: '"JetBrains Mono", "Cascadia Code", ui-monospace, SFMono-Regular, Menlo, Consolas, monospace',
        fontSize: 14,
        lineHeight: 1.25,
        theme: {
            background: "#07090f",
            foreground: "#e8ecf5",
            cursor: "#64d2ff",
            selectionBackground: "rgba(100, 210, 255, 0.28)",
            black: "#181c28", red: "#ff6961", green: "#32d74b", yellow: "#ffd60a",
            blue: "#64d2ff", magenta: "#bf8cff", cyan: "#5ac8fa", white: "#e8ecf5",
            brightBlack: "#5b647a", brightRed: "#ff8982", brightGreen: "#6be57e", brightYellow: "#ffe359",
            brightBlue: "#8ee0ff", brightMagenta: "#d4b2ff", brightCyan: "#8be0ff", brightWhite: "#ffffff",
        },
    });
    const fit = new FitAddon.FitAddon();
    term.loadAddon(fit);
    term.open(document.getElementById("term"));
    fit.fit();

    const basePath = location.pathname.replace(/\/stream\.html$/, "");
    const proto = location.protocol === "https:" ? "wss:" : "ws:";
    const wsUrl = `${proto}//${location.host}${basePath}/shell/ws?cols=${term.cols}&rows=${term.rows}`;

    let ws = null, opened = false, stopped = false;
    const b64encode = str => {
        const bytes = new TextEncoder().encode(str);
        let bin = "";
        for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
        return btoa(bin);
    };
    const b64decodeBytes = b64 => {
        const bin = atob(b64);
        const out = new Uint8Array(bin.length);
        for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
        return out;
    };

    function sendInput(str) {
        if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ t: "in", data: b64encode(str) }));
    }
    function sendResize() {
        fit.fit();
        if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify({ t: "resize", cols: term.cols, rows: term.rows }));
    }

    post("app-ready");
    post("app", { appName: "Terminal" });
    ws = new WebSocket(wsUrl);
    ws.onopen = () => {
        post("connected");
    };
    ws.onmessage = ev => {
        let m; try { m = JSON.parse(ev.data); } catch { return; }
        if (m.t === "opened") {
            opened = true;
            post("video");
            sendResize();
            term.focus();
        } else if (m.t === "data" && m.data) {
            term.write(b64decodeBytes(m.data));
        } else if (m.t === "close") {
            if (m.error) {
                if (!opened) post("log", { line: m.error, level: "fatal" });
                else term.writeln(`\r\n\x1b[31m[Disconnected: ${m.error}]\x1b[0m`);
            }
            if (!stopped) post("ended", { graceful: !m.error, message: m.error || "" });
        }
    };
    ws.onerror = () => {
        if (!opened) post("log", { line: "Couldn't open terminal WebSocket.", level: "fatal" });
    };
    ws.onclose = () => {
        if (!stopped && !opened) post("ended", { graceful: false, message: "Terminal connection closed." });
    };

    term.onData(data => sendInput(data));
    const ro = new ResizeObserver(() => sendResize());
    ro.observe(document.getElementById("term"));
    window.addEventListener("resize", sendResize);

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
        stats: async () => ({ transport: "websocket", route: "tunnel", protocol: "WSS" }),
        snapshot: () => null,
        sendCombo: () => {},
        ctrlC: () => sendInput("\x03"),
        ctrlD: () => sendInput("\x04"),
        ctrlL: () => sendInput("\x0c"),
        clear: () => term.clear(),
        hasClipboard: () => false,
        toggleClipboard: () => false,
        clipboardOpen: () => false,
        clipboardSync: () => "",
        focus: () => term.focus(),
        async stop() { stopped = true; try { ws && ws.close(); } catch { } },
    };
})();
