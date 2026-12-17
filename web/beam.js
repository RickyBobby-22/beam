// Beam: self-hosted remote desktop & terminal hub powered by Beam Engine.
// Served by beam-hub; devices come from /api/beam, each device's API is /d/<device>/api (verified by hub and agent).
(() => {
    "use strict";
    const $ = id => document.getElementById(id);
    const ic = n => `<svg class="ph"><use href="#ph-${n}"/></svg>`;
    const esc = s => String(s ?? "").replace(/[&<>"']/g, c => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]);
    const store = {
        get(k, d = null) { try { const v = localStorage.getItem(k); return v == null ? d : JSON.parse(v); } catch { return d; } },
        set(k, v) { try { v == null ? localStorage.removeItem(k) : localStorage.setItem(k, JSON.stringify(v)); return true; } catch { return false; } },
    };

    // ---------------- config (site-specific names, groups, links) ----------------
    let CFG = {};
    const cfgFor = h => (CFG.hosts && (CFG.hosts[String(h.id)] || CFG.hosts[h.rawName])) || {};
    const nameOf = h => cfgFor(h).name || h.rawName;
    const isPs5 = h => h && h.kind === "ps5";
    const isShell = h => h && h.kind === "shell";
    const groupOf = h => cfgFor(h).group || (isPs5(h) ? "Consoles" : isShell(h) ? "Servers" : "Computers");
    const iconOf = h => cfgFor(h).icon || (isPs5(h) ? "game-controller" : isShell(h) ? "cpu" : "desktop-tower");

    // ---------------- state ----------------
    const hosts = new Map(); // id -> { id, rawName, paired, state, detail, apps }
    let hostsLoaded = false, relayOk = null, me = null, latestAgentVersion = null, userPrefs = { consoles: false };
    let selected = store.get("beam.selected"), view = "host";
    const sessions = []; // { sid, hostId, appId, appName, frame, phase, started, samples, lastStats, log }
    let current = null;  // sid shown full-window
    const DEFAULTS = { res: "native", aspect: "native", codec: "auto", decoder: "webrtc", fps: "60", bitrate: "20000", fit: "contain", transport: "webrtc", app: null, auto: false };
    const prefs = id => ({ ...DEFAULTS, ...(CFG.defaults || {}), ...store.get("beam.prefs." + id, {}) });
    const setPref = (id, k, v) => { const p = store.get("beam.prefs." + id, {}); p[k] = v; store.set("beam.prefs." + id, p); };
    const history = id => store.get("beam.last." + id);
    const shot = id => store.get("beam.shot." + id);
    const sessionOf = hostId => sessions.find(s => s.hostId === hostId);

    // ---------------- API ----------------
    async function api(path, { method = "GET", json, query, timeout = 15000 } = {}) {
        const q = query ? "?" + new URLSearchParams(Object.entries(query).filter(([, v]) => v != null)) : "";
        const init = { method, credentials: "include", headers: {}, signal: AbortSignal.timeout(timeout) };
        if (json !== undefined) { init.headers["Content-Type"] = "application/json"; init.body = JSON.stringify(json); }
        const r = await fetch(path + q, init);
        if (!r.ok) { let t = ""; try { t = (await r.json()).error || ""; } catch { } const e = new Error(t || r.statusText || "HTTP " + r.status); e.status = r.status; throw e; }
        return r;
    }
    const devApi = (h, p, opts) => api(`/d/${h.id}/api${p}`, opts);

    const stateOf = x => x && x.server_state === "Free" ? "ok" : x && x.server_state === "Busy" ? "warn" : null;
    let loadingHosts = false;
    async function loadHosts() {
        if (loadingHosts) return; loadingHosts = true;
        try {
            const resp = await (await api("/api/beam/devices")).json();
            const list = resp.devices || [];
            if (resp.latestAgentVersion) latestAgentVersion = resp.latestAgentVersion;
            const seen = new Set();
            for (const d of list) {
                seen.add(d.id);
                const h = hosts.get(d.id) || { id: d.id, detail: null, apps: null };
                Object.assign(h, { rawName: d.name, kind: d.kind || "pc", capabilities: d.capabilities || [], confirmed: d.confirmed, online: d.online, hostId: d.hostId, lastSeen: d.lastSeen, agentVersion: d.agentVersion, os: d.os });
                if (!d.confirmed) h.state = "pending";
                else if (!d.online) h.state = "bad";
                else if (!h.state || h.state === "bad" || h.state === "pending") h.state = "chk";
                hosts.set(d.id, h);
            }
            for (const id of [...hosts.keys()]) if (!seen.has(id)) hosts.delete(id);
            relayOk = true;
            await Promise.all([...hosts.values()].filter(h => h.confirmed && h.online).map(refreshState));
        } catch (e) {
            relayOk = e.status === 401 ? "auth" : false;
        } finally { loadingHosts = false; hostsLoaded = true; render(); }
    }
    async function refreshState(h) {
        if (isShell(h)) {
            h.state = h.online ? "ok" : "bad";
            return;
        }
        if (isPs5(h)) {
            try {
                const st = await (await devApi(h, "/ps5/status")).json();
                h.detail = st;
                h.state = st.state === "ready" ? "ok" : st.state === "standby" ? "standby" : st.state === "streaming" ? "warn" : "bad";
            } catch { h.state = "bad"; }
            return;
        }
        try {
            h.engine = await (await devApi(h, "/engine/stats", { timeout: 2500 })).json();
            h.state = h.engine.streaming ? "warn" : "ok";
        } catch {
            h.engine = null;
            h.state = "ok";
        }
    }
    async function loadDetail(h) {
        if (!h.confirmed || !h.online) return;
        await refreshState(h);
        try { h.activity = (await (await api(`/api/beam/devices/${h.id}/activity`)).json()).activity; } catch { }
        if (view === "host" && selected === h.id && document.activeElement?.id !== "rename-in") renderHost();
    }

    // ---------------- labels ----------------
    const STATE = {
        chk: { dot: "chk", text: "Checking…", short: "Checking" },
        ok: { dot: "ok", text: "Online · ready", short: "Ready" },
        standby: { dot: "warn", text: "Rest Mode · ready to wake", short: "Standby" },
        warn: { dot: "warn", text: "Online · an app is running", short: "Running" },
        bad: { dot: "bad", text: "Offline: its Beam agent isn't connected", short: "Offline" },
        pending: { dot: "warn", text: "New: waiting for you to confirm it", short: "Confirm" },
    };
    const ago = t => {
        const d = (Date.now() - t) / 1000;
        if (d < 90) return "just now";
        if (d < 3600) return Math.round(d / 60) + " min ago";
        const day = new Date(t), now = new Date();
        const hm = day.toLocaleTimeString([], { hour: "numeric", minute: "2-digit" });
        if (day.toDateString() === now.toDateString()) return "today " + hm;
        const y = new Date(now); y.setDate(now.getDate() - 1);
        if (day.toDateString() === y.toDateString()) return "yesterday " + hm;
        return day.toLocaleDateString([], { weekday: "short", day: "numeric", month: "short" });
    };
    const dur = ms => { const m = Math.round(ms / 60000); if (m < 1) return "under a minute"; return m < 60 ? `${m} min` : `${Math.floor(m / 60)} h ${m % 60} min`; };
    const hueOf = id => [...String(id)].reduce((a, c) => (a * 31 + c.charCodeAt(0)) % 360, 7);
    function codecs(d) {
        const m = d?.server_codec_mode_support; if (m == null) return null;
        const out = [];
        if (m & 0x1) out.push("H.264");
        if (m & 0x100) out.push("HEVC");
        if (m & 0x200) out.push("HEVC 10-bit");
        if (m & 0x30000) out.push("AV1");
        return out.join(", ") || null;
    }
    const routeLabel = s => s.route === "relay" ? `${s.protocol || "UDP"} through TURN` : s.route === "tunnel" ? "TCP through the tunnel" : s.route ? `${s.protocol || "UDP"} direct` : "–";

    // ---------------- ambient glass tint (matched to Den) ----------------
    function sampleArtTintFromImg(src) {
        const img = new Image();
        img.onload = () => {
            try {
                const c = document.createElement("canvas"); c.width = 12; c.height = 7;
                const ctx = c.getContext("2d"); ctx.drawImage(img, 0, 0, 12, 7);
                const d = ctx.getImageData(0, 0, 12, 7).data;
                let r = 0, g = 0, b = 0, n = 0;
                for (let i = 0; i < d.length; i += 4) { r += d[i]; g += d[i + 1]; b += d[i + 2]; n++; }
                let R = r / n, G = g / n, B = b / n; const m = (R + G + B) / 3;
                R = m + (R - m) * 1.3; G = m + (G - m) * 1.3; B = m + (B - m) * 1.3;
                const k = Math.min(1, 26 / Math.max(R, G, B, 1));
                document.documentElement.style.setProperty("--art-rgb", [R, G, B].map(v => Math.max(6, Math.round(v * k))).join(","));
            } catch { }
        };
        img.src = src;
    }
    function setHueTint(hue) {
        const h = ((hue % 360) + 360) % 360, c = 18, x = c * (1 - Math.abs((h / 60) % 2 - 1));
        let r = 0, g = 0, b = 0;
        if (h < 60) [r, g, b] = [c, x, 0]; else if (h < 120) [r, g, b] = [x, c, 0]; else if (h < 180) [r, g, b] = [0, c, x];
        else if (h < 240) [r, g, b] = [0, x, c]; else if (h < 300) [r, g, b] = [x, 0, c]; else [r, g, b] = [c, 0, x];
        document.documentElement.style.setProperty("--art-rgb", [r, g, b].map(v => Math.round(v + 8)).join(","));
    }

    // ---------------- sidebar + mobile host strip ----------------
    function sortedHosts() {
        const order = Object.keys(CFG.hosts || {});
        return [...hosts.values()].filter(h => userPrefs.consoles || !isPs5(h)).sort((a, b) => {
            const ia = order.indexOf(String(a.id)), ib = order.indexOf(String(b.id));
            if (ia !== ib) return (ia < 0 ? 999 : ia) - (ib < 0 ? 999 : ib);
            return nameOf(a).localeCompare(nameOf(b));
        });
    }
    function renderSide() {
        const q = $("q").value.trim().toLowerCase();
        const all = sortedHosts();
        const list = all.filter(h => !q || nameOf(h).toLowerCase().includes(q));
        const groups = [...new Set(list.map(groupOf))];
        $("count").textContent = all.length || "";
        $("row-all").setAttribute("aria-current", String(view === "all"));
        $("groups").innerHTML = groups.map(g => `
          <div><div class="sec-label"><span>${esc(g)}</span></div><div class="list">
          ${list.filter(h => groupOf(h) === g).map(h => {
            const live = !!sessionOf(h.id), st = STATE[h.state] || STATE.chk;
            return `<button class="row" type="button" data-host="${h.id}" aria-current="${view === "host" && selected === h.id}">
              <span class="ic">${ic(iconOf(h))}<span class="sd ${live ? "live" : st.dot}"></span></span>
              <span class="nm">${esc(nameOf(h))}</span><span class="ms ${live ? "live" : ""}">${live ? "Streaming" : st.short}</span></button>`;
          }).join("")}</div></div>`).join("") || (q ? `<div class="sec-label">No matches</div>` : "");

        const pillCls = "live-tag" + (relayOk === true ? "" : relayOk === null ? " chk" : relayOk === "auth" ? " off" : " bad");
        const pillText = relayOk === true ? "Live" : relayOk === null ? "Connecting…" : relayOk === "auth" ? "Sign in" : "Offline";
        $("relay-pill").className = pillCls; $("relay-pill").textContent = pillText;
        $("m-relay-pill").className = pillCls; $("m-relay-pill").textContent = pillText;
        $("relay-text").textContent = relayOk === true ? `${all.filter(h => h.state === "ok" || h.state === "warn").length} of ${all.length} online` : relayOk === null ? "Connecting to relay…" : relayOk === "auth" ? "Not signed in" : "Relay unreachable";
        $("who").textContent = me ? `Signed in as ${me}` : "";

        $("m-hosts").innerHTML = all.map(h => {
            const live = !!sessionOf(h.id), st = STATE[h.state] || STATE.chk;
            return `<button class="mh-chip" type="button" data-host="${h.id}" aria-current="${view === "host" && selected === h.id}"><span class="sd ${live ? "live" : st.dot}"></span>${esc(nameOf(h))}</button>`;
        }).join("");
    }

    // ---------------- tvOS sliding tab droplet (matched to Den) ----------------
    let lastTabKey = null, lensTimer = null;
    function placeTabLens(animate) {
        const bar = $("tabs"), lens = $("tab-lens");
        if (!bar || !lens) return;
        const curEl = bar.querySelector('.tab[aria-selected="true"]') || bar.querySelector(".tab");
        if (!curEl) return;
        const key = curEl.dataset.tab;
        const prevEl = lastTabKey && bar.querySelector(`.tab[data-tab="${CSS.escape(lastTabKey)}"]`);
        const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
        const x = curEl.offsetLeft, w = curEl.offsetWidth;
        clearTimeout(lensTimer);
        if (animate && !reduce && prevEl && prevEl !== curEl) {
            const l = Math.min(prevEl.offsetLeft, x);
            const r = Math.max(prevEl.offsetLeft + prevEl.offsetWidth, x + w);
            lens.classList.add("stretching");
            lens.style.transition = "";
            lens.style.width = (r - l) + "px";
            lens.style.transform = `translate3d(${l}px, 0, 0) scaleY(.80)`;
            lensTimer = setTimeout(() => {
                lens.classList.remove("stretching");
                lens.style.width = w + "px";
                lens.style.transform = `translate3d(${x}px, 0, 0) scaleY(1)`;
            }, 165);
        } else {
            lens.classList.remove("stretching");
            lens.style.transition = !animate || reduce ? "none" : "";
            lens.style.width = w + "px";
            lens.style.transform = `translate3d(${x}px, 0, 0) scaleY(1)`;
            if (!animate || reduce) requestAnimationFrame(() => { lens.style.transition = ""; });
        }
        lastTabKey = key;
    }

    function renderTabs(animate = false) {
        const activeTab = current ? current : view === "all" ? "all" : "home";
        const bar = $("tabs");
        bar.querySelectorAll(".tab").forEach(el => el.remove());
        bar.insertAdjacentHTML("beforeend",
            `<button class="tab" role="tab" type="button" aria-selected="${activeTab === "home"}" data-tab="home">${ic("house")}Home</button>` +
            `<button class="tab" role="tab" type="button" aria-selected="${activeTab === "all"}" data-tab="all">${ic("desktop-tower")}All devices</button>` +
            sessions.map(s => { const h = hosts.get(s.hostId); const dot = s.phase === "live" ? "ok" : s.phase === "error" ? "bad" : "chk"; return `<button class="tab" role="tab" type="button" aria-selected="${activeTab === s.sid}" data-tab="${s.sid}"><span class="sd ${dot}"></span>${esc(h ? nameOf(h) : "Session")}<span class="tx" data-close="${s.sid}" title="Disconnect" role="button" aria-label="Disconnect">${ic("x")}</span></button>`; }).join(""));
        $("sb-tabs").innerHTML = sessions.map(s => {
            const h = hosts.get(s.hostId), nm = h ? nameOf(h) : "Session";
            const dot = s.phase === "live" ? "ok" : s.phase === "error" ? "bad" : "chk";
            return `<button class="sb ${current === s.sid ? "cur" : ""}" role="tab" aria-selected="${current === s.sid}" type="button" data-tab="${s.sid}"><span class="sd ${dot}"></span>${esc(nm)}<span class="tx" data-close="${s.sid}" title="Disconnect" role="button" aria-label="Disconnect ${esc(nm)}">${ic("x")}</span></button>`;
        }).join("");
        placeTabLens(animate);
    }
    function renderQuickMenu() {
        const avail = sortedHosts().filter(h => h.confirmed && !sessionOf(h.id));
        const items = avail.map(h => {
            const st = STATE[h.state] || STATE.chk;
            const ready = h.state === "ok" || h.state === "warn" || (isPs5(h) && h.state === "standby");
            return `<button class="mi" type="button" role="menuitem" data-quick-connect="${h.id}" ${ready ? "" : "disabled"}><span class="mi-l"><span class="sd ${st.dot}"></span>${esc(nameOf(h))}</span><kbd>${isPs5(h) && h.state === "standby" ? "Wake" : st.short}</kbd></button>`;
        }).join("");
        $("quick-menu").innerHTML = (items || `<div class="mi" style="color:var(--label-3);cursor:default">No other devices</div>`) +
            `<div class="msep"></div><button class="mi" type="button" role="menuitem" data-quick-home><span class="mi-l">${ic("house")}Manage devices…</span></button>`;
    }

    // ---------------- host page ----------------
    function previewHTML(h, cls = "") {
        const img = shot(h.id);
        return img ? `<div class="shot ${cls}"><img src="${img}" alt=""></div>`
            : `<div class="shot empty ${cls}" style="--hue:${hueOf(h.id)}"><span>${ic(iconOf(h))}${isShell(h) ? "Terminal sessions open directly in your browser" : "A preview shows up after your first session"}</span></div>`;
    }
    function connectBtn(h, big = true) {
        const s = sessionOf(h.id);
        const cls = `btn act ${big ? "big" : ""}`;
        if (s) return `<button class="${cls}" type="button" data-connect="${h.id}">${ic("monitor-play")}${big ? "Return to session" : "Return"}</button>`;
        if (h.state === "pending") return `<button class="${cls}" type="button" data-confirm="${h.id}">${ic("check")}${big ? "Yes, this is my device" : "Confirm"}</button>`;
        if (h.state === "bad") return `<button class="btn ${big ? "big" : ""}" type="button" disabled>Offline</button>`;
        if (isPs5(h) && h.state === "standby") return `<button class="${cls}" type="button" data-connect="${h.id}">${ic("power")}${big ? "Wake & Play" : "Wake"}</button>`;
        if (isShell(h)) return `<button class="${cls}" type="button" data-connect="${h.id}" ${h.state === "chk" ? "disabled" : ""}>${ic("cpu")}${big ? "Open terminal" : "Terminal"}</button>`;
        return `<button class="${cls}" type="button" data-connect="${h.id}" ${h.state === "chk" ? "disabled" : ""}>${ic("play")}Connect</button>`;
    }
    function renderHost() {
        const h = hosts.get(selected);
        if (!h) { renderEmpty(); return; }
        const p = prefs(h.id), st = STATE[h.state] || STATE.chk, c = cfgFor(h), sess = sessionOf(h.id), last = history(h.id);
        $("crumb").innerHTML = `${esc(groupOf(h))} / <b>${esc(nameOf(h))}</b>`;
        const links = (c.links || []).map(l => `<a class="btn" href="${esc(l.url)}" target="_blank" rel="noopener">${ic("arrow-square-out")}${esc(l.label)}</a>`).join("");
        const off = h.state === "bad" || h.state === "pending";
        const engSummary = h.engine ? `Beam Engine · ${esc(h.engine.encoder || "H.264")}${h.engine.encodeUs ? ` (${(h.engine.encodeUs / 1000).toFixed(1)} ms)` : ""}` : "Beam Engine";
        $("view-host").innerHTML = `
        <div style="display:flex;flex-direction:column;gap:16px">
        <div class="hero panel">
          <div class="preview ${h.state === "bad" ? "off" : ""}" ${off ? "" : `data-connect="${h.id}" role="button" tabindex="0" aria-label="Connect to ${esc(nameOf(h))}"`}>${previewHTML(h)}
            <span class="pv-shade"></span>${off ? "" : `<span class="pv-play">${ic(sess ? "monitor-play" : "play")}</span>`}
            <span class="pv-tag">${ic("clock")}${sess ? "Live now" : last ? "Last session " + ago(last.ended) : "No sessions yet"}</span></div>
          <div class="hero-info">
            <span class="h-status"><span class="sd ${sess ? "ok" : st.dot}"></span>${sess ? "Streaming to this browser" : st.text}</span>
            <h1>${esc(nameOf(h))}</h1><p>${esc(c.subtitle || h.os || "")}</p>
            <dl class="facts">
              <dt>Connection</dt><dd>${h.online ? (isPs5(h) ? "PS5 bridge connected" : "Beam agent connected") + (h.agentVersion ? ` (v${esc(h.agentVersion)})` : "") : h.lastSeen ? "Agent last seen " + esc(ago(h.lastSeen)) : "Agent never connected"}</dd>
              <dt>Last session</dt><dd>${last ? `${esc(ago(last.ended))} · ${dur(last.ended - last.started)}` : "None yet"}</dd>
              <dt>${isShell(h) ? "Mode" : "Engine"}</dt><dd>${isShell(h) ? "Linux PTY · WebSocket" : isPs5(h) ? "H.264 · Opus (Remote Play)" : engSummary}</dd>
            </dl>
            <div class="cta">
              ${connectBtn(h)}
              ${isPs5(h) && (h.state === "ok" || h.state === "warn") ? `<button class="btn big" type="button" data-ps5-sleep="${h.id}">${ic("power")}Rest Mode</button>` : ""}
              ${links}
              <span class="more-wrap"><button class="btn big icon" type="button" id="more-btn" aria-label="More" aria-haspopup="menu" aria-expanded="false">${ic("dots-three-vertical")}</button>
                <span class="more-menu glass" id="more-menu" role="menu">
                  <button class="mi" type="button" data-refresh="${h.id}">Check again</button>
                  ${h.online && latestAgentVersion && h.agentVersion && h.agentVersion !== latestAgentVersion ? `<button class="mi" type="button" data-update-agent="${h.id}">Update agent (to v${esc(latestAgentVersion)})</button>` : ""}
                  ${isPs5(h) && (h.state === "ok" || h.state === "warn") ? `<button class="mi" type="button" data-ps5-sleep="${h.id}">Put in Rest Mode</button>` : ""}
                  <button class="mi" type="button" data-rename="${h.id}">Rename</button>
                  <button class="mi danger" type="button" data-remove="${h.id}">Remove from Beam</button>
                </span></span>
              ${h.state === "warn" && !sess ? `<span class="note">A stream is currently active on this device. Connecting will take over the session.</span>` : h.state === "bad" ? `<span class="note">${isShell(h) ? `Is ${esc(nameOf(h))} on and online? Check that beam-agent.service is running.` : isPs5(h) ? `Is the PS5 bridge PC on and online? Check that beam-agent is running.` : `Is ${esc(nameOf(h))} on and online? The Beam agent starts with Windows.`}</span>` : h.state === "pending" ? `<span class="note">Beam Setup added this device to your account. Confirm it before anyone can connect to it. Didn't set it up yourself? Remove it.</span>` : ""}
            </div>
          </div>
        </div>
        <div class="grid3${isShell(h) ? " cols-2" : ""}">
          ${isShell(h) ? "" : `<div class="card panel">
            <div class="card-h"><b>Stream settings</b><span class="st">Saved locally</span></div>
            ${isPs5(h) ? (
              seg("Resolution", "ps5Res", [["720p", "720p"], ["1080p", "1080p"]], { ps5Res: p.ps5Res || "1080p" }) +
              seg("Frame rate", "ps5Fps", [["30", "30"], ["60", "60"]], { ps5Fps: p.ps5Fps || "60" }) +
              seg("Quality", "ps5Bitrate", [["10000", "10 Mbps"], ["15000", "15 Mbps"], ["30000", "30 Mbps"]], { ps5Bitrate: p.ps5Bitrate || "15000" })
            ) : (
              seg("Aspect ratio", "aspect", [["native", "Native"], ["viewer", "This screen"], ["16:9", "16:9"], ["16:10", "16:10"], ["21:9", "21:9"]], p) +
              seg("Resolution", "res", [["native", "Native"], ["720p", "720p"], ["1080p", "1080p"], ["1440p", "1440p"], ["4k", "4K"]], p) +
              seg("Codec", "codec", [["auto", "H.264"], ["hevc", "HEVC"], ["av1", "AV1"]], p) +
              seg("Frame rate", "fps", [["30", "30"], ["60", "60"], ["120", "120"]], p) +
              seg("Quality", "bitrate", [["10000", "10 Mbps"], ["20000", "20 Mbps"], ["40000", "40 Mbps"]], p)
            )}
            <div class="hint">Video goes straight to this browser when the network allows it, otherwise through Cloudflare's relay.</div>
          </div>`}
          ${lastCard(h, last)}
          <div class="card panel">
            <div class="card-h"><b>${isPs5(h) ? "This console" : isShell(h) ? "This server" : "This computer"}</b><span class="st">Secured</span></div>
            <div class="card-body-split">
              <div style="display:flex;flex-direction:column;gap:12px">
                ${tog("lightning", "Connect when Beam opens", "Once per browser tab, after a 3 second countdown", "auto", !!p.auto)}
                ${CFG.clipboard ? tog("clipboard-text", "Clipboard sync", clipboardSub(), "clip", clipboardOn()) : ""}
              </div>
              ${activityHTML(h)}
            </div>
            ${c.notes ? `<div class="info-row"><span>Notes</span><span>${esc(c.notes)}</span></div>` : ""}
          </div>
        </div></div>`;
        const img = shot(h.id);
        if (img) {
            $("bgwall").style.background = `center / cover no-repeat url("${img}")`;
            sampleArtTintFromImg(img);
        } else {
            const hue = hueOf(h.id);
            $("bgwall").style.background = `radial-gradient(52% 60% at 74% 26%, hsla(${hue}, 82%, 62%, .36), transparent 64%), radial-gradient(46% 52% at 22% 72%, hsla(${hue - 24}, 82%, 58%, .24), transparent 60%), radial-gradient(38% 45% at 54% 92%, hsla(${hue + 38}, 78%, 60%, .22), transparent 62%), #07090e`;
            setHueTint(hue);
        }
    }
    function activityHTML(h) {
        const a = (h.activity || []).filter(x => x.type === "stream" || x.type === "shell").slice(0, 3);
        if (!a.length) return `<div class="act-block"><span class="act-lb">Recent connections</span><span class="muted">None yet</span></div>`;
        return `<div class="act-block"><span class="act-lb">Recent connections</span><ul class="act-list">${a.map(x => `<li><span>${esc(x.user === me ? "You" : x.user)} · ${esc(ago(x.at))}</span><span>${x.ip ? esc(x.ip) : ""}</span></li>`).join("")}</ul></div>`;
    }
    const clipboardOn = () => { try { return localStorage.getItem("clipbridge.sync") !== "off"; } catch { return true; } };
    const clipboardSub = () => { let t = null; try { t = localStorage.getItem("clipbridge.token"); } catch { } return t ? "Copy on one side, paste on the other (text)" : "Set it up from Clipboard in a session first"; };
    const seg = (label, key, opts, p) => `<div class="set-row"><span>${label}</span><div class="seg" role="group" aria-label="${label}" data-key="${key}">
        ${opts.map(([v, t]) => `<button type="button" data-v="${v}" aria-pressed="${String(p[key]) === v}">${t}</button>`).join("")}</div></div>`;
    const tog = (icon, t, sub, key, on) => `<div class="toggle-row"><span class="tr-ic">${ic(icon)}</span><span class="tr-tx"><b>${t}</b><small>${sub}</small></span>
        <button class="sw" type="button" role="switch" aria-label="${t}" aria-checked="${on}" data-sw="${key}"></button></div>`;
    function lastCard(h, last) {
        const head = `<div class="card-h"><b>Last session</b><span class="st">${last ? esc(ago(last.ended)) : ""}</span></div>`;
        if (isShell(h)) {
            if (!last) return `<div class="card panel">${head}<p class="muted" style="margin:0">Duration and transport details from your next terminal session show up here.</p></div>`;
            return `<div class="card panel">${head}
                <div class="stats4">
                  <div class="stat"><strong>${esc(dur(last.ended - last.started))}</strong><span>Duration</span></div>
                  <div class="stat"><strong>WSS</strong><span>Transport</span></div>
                </div>
                <div class="route">Terminal · ended ${esc(ago(last.ended))}</div>
              </div>`;
        }
        if (!last) return `<div class="card panel">${head}<p class="muted" style="margin:0">Latency, frame rate and bitrate from your next session show up here.</p></div>`;
        const n = (v, dp = 0) => v == null || isNaN(v) ? "–" : Number(v).toFixed(dp);
        return `<div class="card panel">${head}
            <div class="stats4">
              <div class="stat"><strong>${n(last.rtt)}<small>ms</small></strong><span>Typical latency</span></div>
              <div class="stat"><strong>${n(last.fps)}<small>fps</small></strong><span>Frame rate</span></div>
              <div class="stat"><strong>${n(last.mbps, 1)}<small>Mbps</small></strong><span>Bitrate</span></div>
              <div class="stat"><strong>${last.drop == null ? "–" : last.drop === 0 ? "0" : n(last.drop, last.drop < 1 ? 2 : 1)}<small>%</small></strong><span>Frames dropped</span></div>
            </div>
            ${last.series && last.series.length > 2 ? `<div class="spark-box"><div class="sp-h"><span>Latency over the session</span><span>${n(Math.min(...last.series))}–${n(Math.max(...last.series))} ms</span></div>${spark(last.series)}</div>` : ""}
            <div class="route">${esc(dur(last.ended - last.started))} · ${esc(last.app || "")} · went over <b>${esc(routeLabel(last))}</b>${last.codec ? ` · ${esc(last.codec)}` : ""}</div>
          </div>`;
    }
    function spark(pts) {
        const max = Math.max(...pts) * 1.15 || 1, w = 300, hgt = 42;
        const coords = pts.map((p, i) => [+(i / (pts.length - 1) * w).toFixed(1), +(hgt - 3 - p / max * (hgt - 8)).toFixed(1)]);
        const line = coords.map(c => c.join(",")).join(" ");
        const area = `M0,${hgt} L${coords.map(c => c.join(",")).join(" L")} L${w},${hgt} Z`;
        const last = coords[coords.length - 1];
        return `<svg class="spark" viewBox="0 0 ${w} ${hgt}" preserveAspectRatio="none" aria-hidden="true"><path d="${area}" fill="url(#spBlue)"/><polyline points="${line}" fill="none" stroke="#64d2ff" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round" vector-effect="non-scaling-stroke"/><circle cx="${last[0]}" cy="${last[1]}" r="2.8" fill="#64d2ff"/></svg>`;
    }
    function renderEmpty() {
        $("crumb").innerHTML = "";
        const msg = relayOk === "auth" ? ["Sign in first", "Your sign-in expired. Reload the page to sign in again.", `<button class="btn" type="button" onclick="location.reload()">Reload</button>`]
            : relayOk === false ? ["Can't reach Beam", "The Beam server didn't answer. Try again in a moment.", `<button class="btn" type="button" data-reload>Try again</button>`]
            : !hostsLoaded ? ["Looking for devices…", "", ""]
            : ["Add your first device", "Download Beam Setup for Windows or run the one-line Linux installer, then confirm it here. No ports to open, no VPN.", `<button class="btn act" type="button" data-open-add>${ic("plus")}Add a device</button>`];
        $("view-host").innerHTML = `<div class="empty-card panel">${ic("monitor")}<h2>${msg[0]}</h2>${msg[1] ? `<p>${msg[1]}</p>` : ""}${msg[2]}</div>`;
    }

    // ---------------- overview ----------------
    function renderAll() {
        $("crumb").innerHTML = `<b>All devices</b>`;
        const hs = sortedHosts();
        $("view-all").innerHTML = `<div style="display:flex;flex-direction:column;gap:16px">
          <div class="ov-h"><h2>All devices</h2><span>${hs.filter(h => h.state === "ok").length} of ${hs.length} ready</span></div>
          <div class="ov-grid">${hs.map(h => {
            const live = !!sessionOf(h.id), st = STATE[h.state] || STATE.chk;
            return `<div class="hcard panel">
              <div class="preview ${h.state === "bad" ? "off" : ""}" data-host="${h.id}" role="button" tabindex="0" aria-label="Open ${esc(nameOf(h))}">${previewHTML(h)}<span class="pv-shade"></span></div>
              <div class="hc-row"><div class="tt" data-host="${h.id}" role="button" tabindex="0"><b>${esc(nameOf(h))}</b><span><span class="sd ${live ? "ok" : st.dot}"></span>${live ? "Streaming" : st.short} · ${esc(groupOf(h))}</span></div>
              ${connectBtn(h, false)}</div></div>`;
          }).join("")}</div></div>`;
    }

    let lastScrollKey = "";
    function render(animateTabs = false) {
        const vis = sortedHosts();
        if (hostsLoaded && (selected == null || !vis.some(h => h.id === selected))) {
            const f = vis[0];
            selected = f ? f.id : null;
        }
        renderSide();
        renderTabs(animateTabs);
        $("banner").innerHTML = relayOk === false && hosts.size ? `<div class="banner bad">${ic("warning-circle")}<span class="tx"><b>Lost contact with the relay</b><span>Showing the last known state. Beam keeps trying.</span></span></div>` : "";
        $("view-host").hidden = view !== "host"; $("view-all").hidden = view !== "all";
        const scrollKey = view + ":" + (view === "host" ? (selected ?? "") : "");
        if (scrollKey !== lastScrollKey) { lastScrollKey = scrollKey; const ms = $("main-scroll"); if (ms) ms.scrollTop = 0; }
        if (document.activeElement?.id === "rename-in") return;
        if (view === "host") renderHost(); else renderAll();
    }

    // ---------------- sessions ----------------
    let sidN = 0;
    function connect(hostId) {
        const h = hosts.get(hostId);
        if (!h) return;
        const existing = sessionOf(hostId);
        if (existing) { showSession(existing.sid); return; }
        if (h.state === "bad" || h.state === "pending" || h.state === "chk") return;
        const p = prefs(hostId);
        const sid = "s" + (++sidN) + "-" + Date.now().toString(36);
        let q, appId = null, appName = "PlayStation 5", frameUrl = null, sessKind = h.kind || "pc";
        if (isPs5(h)) {
            q = new URLSearchParams({ videoSize: p.ps5Res || "1080p", fps: p.ps5Fps || "60", bitrate: p.ps5Bitrate || "15000", beamSession: sid });
            frameUrl = `/d/${hostId}/stream.html?` + q;
        } else if (isShell(h)) {
            appName = "Terminal";
            q = new URLSearchParams({ beamSession: sid });
            frameUrl = `/d/${hostId}/stream.html?` + q;
        } else {
            appName = "Desktop";
            sessKind = "engine";
            q = new URLSearchParams({ fps: p.fps, bitrate: p.bitrate, videoSize: p.res, aspect: p.aspect || "native", codec: p.codec || "auto", decoder: p.decoder || "webrtc", fit: p.fit || "contain", beamSession: sid });
            frameUrl = `/d/${hostId}/engine/?` + q;
        }
        const frame = document.createElement("iframe");
        frame.title = `${nameOf(h)} remote stream`;
        frame.allow = "clipboard-read; clipboard-write; autoplay; gamepad; keyboard-map";
        frame.dataset.sid = sid;
        const s = { sid, hostId, kind: sessKind, appId, appName, frame, phase: "connecting", started: Date.now(), samples: [], lastStats: null, log: [], loads: 0, step: 0 };
        frame.addEventListener("load", () => onFrameLoad(s));
        frame.src = frameUrl;
        sessions.push(s);
        $("frames").appendChild(frame);
        showSession(sid);
        paintConnecting(s);
    }
    function onFrameLoad(s) {
        s.loads++;
        let path = "";
        try { path = s.frame.contentWindow.location.pathname; } catch { }
        // Moonlight leaves the stream page when the stream ends (it navigates the frame back to its home page).
        if (s.loads > 1 || !/(stream\.html|\/engine\/?)$/.test(path)) endSession(s, "ended");
    }
    function bridge(s) { try { return s.frame.contentWindow.beamBridge || null; } catch { return null; } }
    function stepTexts(s) {
        const h = hosts.get(s.hostId), n = h ? nameOf(h) : "the device";
        if (s.kind === "shell") return [`Reaching ${n}`, "Opening terminal", "Starting login shell"];
        return [`Reaching ${n}`, `Starting ${s.appName}`, "Setting up the video link"];
    }
    function paintConnecting(s) {
        if (current !== s.sid) return;
        const show = s.phase === "connecting" || s.phase === "error";
        $("connecting").hidden = !show || s.detailsShown;
        if (!show) return;
        const h = hosts.get(s.hostId);
        $("conn-title").textContent = s.phase === "error" ? `Couldn't connect to ${h ? nameOf(h) : "it"}` : `Connecting to ${h ? nameOf(h) : "computer"}`;
        const texts = stepTexts(s);
        document.querySelectorAll("#connecting .step").forEach((el, k) => {
            const fail = s.phase === "error" && k === s.step;
            el.className = "step" + (k < s.step ? " done" : fail ? " fail" : k === s.step ? " doing" : "");
            el.querySelector(".si").innerHTML = k < s.step ? ic("check") : fail ? ic("x") : "";
            el.querySelector(".tx").textContent = texts[k];
        });
        $("conn-log").textContent = s.phase === "connecting" ? (s.log[s.log.length - 1] || "") : "";
        $("conn-err").hidden = s.phase !== "error";
        $("conn-err").textContent = s.error || "";
        $("conn-details").hidden = s.phase !== "error";
        $("conn-cancel").textContent = s.phase === "error" ? "Close" : "Cancel";
    }
    window.addEventListener("message", e => {
        if (e.origin !== location.origin || !e.data || e.data.beam !== 1) return;
        const s = sessions.find(x => x.sid === e.data.sessionId);
        if (!s) return;
        const d = e.data;
        switch (d.type) {
            case "app-ready": s.step = Math.max(s.step, 1); break;
            case "app": s.appName = d.appName || s.appName; s.step = Math.max(s.step, 2); break;
            case "connected": s.step = Math.max(s.step, 2); break;
            case "video": goLive(s); break;
            case "top-edge": if (current === s.sid) { showBar(); hideBar(1500); } break;
            case "top-leave": if (current === s.sid && $("sbar").classList.contains("show")) hideBar(300); break;
            case "toggle-bar": if (current === s.sid) toggleBar(); break;
            case "monitors":
                if (Array.isArray(d.monitors)) {
                    s.monitors = d.monitors;
                    s.activeMonitor = Number(d.active) || 0;
                    const h = hosts.get(s.hostId);
                    if (h && h.engine) { h.engine.monitors = d.monitors; h.engine.monitor = s.activeMonitor; }
                    if (current === s.sid) renderMonMenu(s);
                }
                break;
            case "clip":
                if (d.state === "pending" && d.text && navigator.clipboard?.writeText) {
                    navigator.clipboard.writeText(d.text).then(() => {
                        bridge(s)?.markClipSynced?.();
                        if (current === s.sid) paintClip();
                    }).catch(() => {});
                }
                if (current === s.sid) {
                    paintClip();
                    if ($("clip-menu").classList.contains("open")) renderClipMenu(s);
                }
                break;
            case "log":
                if (d.line) { s.log.push(d.line); if (s.log.length > 200) s.log.shift(); }
                if (d.level === "fatal" || d.level === "fatalDescription") { s.phase = "error"; s.error = (s.error ? s.error + "\n" : "") + d.line; }
                break;
            case "ended":
                if (!d.graceful) { s.phase = "error"; s.error = d.message || "The stream closed unexpectedly."; }
                else if (s.kind === "ps5" || s.kind === "shell" || s.kind === "engine") {
                    if (d.message) toast(d.message);
                    endSession(s, "ended");
                    return;
                }
                break;
        }
        paintConnecting(s); renderTabs();
    });
    function goLive(s) {
        if (s.phase === "live") return;
        s.phase = "live"; s.step = 3; s.liveAt = Date.now();
        const h = hosts.get(s.hostId); if (h) h.state = "warn";
        paintConnecting(s); render();
        if (current === s.sid) { flashBar(); focusFrame(s); }
        setTimeout(() => takeShot(s), 4000);
    }
    function takeShot(s) {
        const b = bridge(s); if (!b || s.phase !== "live") return;
        const img = b.snapshot();
        if (img && img.length > 2000) store.set("beam.shot." + s.hostId, img);
    }
    function focusFrame(s) { try { s.frame.contentWindow.focus(); bridge(s)?.focus(); } catch { } }

    function showSession(sid) {
        const s = sessions.find(x => x.sid === sid); if (!s) return;
        current = sid;
        for (const x of sessions) x.frame.classList.toggle("bg", x.sid !== sid);
        $("session").hidden = false; document.body.style.overflow = "hidden";
        $("sb-stats").hidden = s.kind === "shell";
        if (s.kind === "shell") setStats(false);
        renderKeysMenu(s);
        renderMonMenu(s);
        renderQualMenu(s);
        closeMenus(); paintConnecting(s); render(true); paintClip();
        if (!$("statov").hidden) paintStats();
        if (s.phase === "live") { flashBar(); focusFrame(s); }
    }
    function hideSession() {
        current = null; $("session").hidden = true; $("session").classList.remove("fs"); document.body.style.overflow = "";
        closeMenus(); setStats(false);
        if (document.fullscreenElement) document.exitFullscreen().catch(() => { });
        render(true);
    }
    async function disconnect(sid) {
        const s = sessions.find(x => x.sid === sid); if (!s) return;
        takeShot(s);
        const b = bridge(s);
        if (b) { try { await Promise.race([b.stop(), new Promise(r => setTimeout(r, 2500))]); } catch { } }
        endSession(s, "user");
    }
    function endSession(s, why) {
        const k = sessions.indexOf(s); if (k < 0) return;
        if (s.phase === "error" && why !== "user") return; // keep the error visible until closed
        sessions.splice(k, 1);
        saveSummary(s);
        s.frame.remove();
        const h = hosts.get(s.hostId); if (h && h.state === "warn") h.state = "ok";
        if (current === s.sid) { const next = sessions[sessions.length - 1]; next ? showSession(next.sid) : hideSession(); }
        else render();
        if (why === "ended") toast(`Session with ${h ? nameOf(h) : "the computer"} ended`);
        setTimeout(loadHosts, 1500);
    }
    function saveSummary(s) {
        if (!s.liveAt) return;
        const smp = s.samples;
        const med = a => { const v = a.filter(x => x != null && isFinite(x)).sort((x, y) => x - y); return v.length ? v[Math.floor(v.length / 2)] : null; };
        const rtts = smp.map(x => x.rttMs).filter(x => x != null);
        let series = rtts;
        if (series.length > 40) { const step = series.length / 40; series = Array.from({ length: 40 }, (_, i) => { const a = series.slice(Math.floor(i * step), Math.floor((i + 1) * step)); return Math.round(a.reduce((p, c) => p + c, 0) / a.length); }); }
        const lastS = smp[smp.length - 1] || {}, firstS = smp[0] || {};
        let drop = null;
        if (lastS.framesDecoded != null && firstS.framesDecoded != null) {
            const dec = lastS.framesDecoded - firstS.framesDecoded, dr = (lastS.framesDropped || 0) - (firstS.framesDropped || 0);
            if (dec + dr > 0) drop = dr / (dec + dr) * 100;
        }
        store.set("beam.last." + s.hostId, {
            started: s.liveAt, ended: Date.now(), app: s.appName,
            rtt: med(rtts), fps: med(smp.map(x => x.fps)), mbps: med(smp.map(x => x.mbps)), drop,
            series: series.map(x => Math.round(x)), route: lastS.route, protocol: lastS.protocol, codec: lastS.codec, transport: lastS.transport,
        });
    }
    // Sample stats every 2 s for every live session (for the Last session card); the Stats panel reads faster.
    setInterval(async () => {
        for (const s of sessions) {
            if (s.phase !== "live") continue;
            const b = bridge(s); if (!b) continue;
            try { const st = await b.stats(); s.lastStats = st; s.samples.push(st); if (s.samples.length > 2000) s.samples.splice(0, 1000); } catch { }
            if (Date.now() - (s.shotAt || 0) > 60000) { s.shotAt = Date.now(); takeShot(s); }
        }
    }, 2000);

    // ---------------- session toolbar ----------------
    const KEYS = [
        ["Windows key", "Win", [["MetaLeft", "Meta"]]],
        ["Switch window", "Alt + Tab", [["AltLeft", "Alt"], ["Tab", "Tab"]]],
        ["Task Manager", "Ctrl + Shift + Esc", [["ControlLeft", "Control"], ["ShiftLeft", "Shift"], ["Escape", "Escape"]]],
        ["Show desktop", "Win + D", [["MetaLeft", "Meta"], ["KeyD", "d"]]],
        ["Close window", "Alt + F4", [["AltLeft", "Alt"], ["F4", "F4"]]],
        ["Hide or show the host's cursor", "Ctrl + Alt + Shift + N", [["ControlLeft", "Control"], ["AltLeft", "Alt"], ["ShiftLeft", "Shift"], ["KeyN", "N"]]],
    ];
    const KEYS_PS5 = [
        ["PS Button", "psButton"],
        ["Hold PS Button (Home)", "psHold"],
        ["Touchpad Click", "touchpad"],
        ["Options", "options"],
        ["Create", "create"],
        ["Put PS5 in Rest Mode", "sleep"],
    ];
    const KEYS_SHELL = [
        ["Interrupt", "Ctrl + C", "ctrlC"],
        ["End of input (EOF)", "Ctrl + D", "ctrlD"],
        ["Redraw screen", "Ctrl + L", "ctrlL"],
        ["Clear scrollback", "", "clear"],
    ];
    function renderKeysMenu(s) {
        if (s && s.kind === "ps5") {
            $("sb-keys").querySelector(".lbl").textContent = "PS5";
            $("keys-menu").innerHTML = KEYS_PS5.map(([lbl, act]) => `<button class="mi" type="button" role="menuitem" data-key-a="${act}">${lbl}</button>`).join("");
        } else if (s && s.kind === "shell") {
            $("sb-keys").querySelector(".lbl").textContent = "Terminal";
            $("keys-menu").innerHTML = KEYS_SHELL.map(([lbl, kbd, act]) => `<button class="mi" type="button" role="menuitem" data-key-a="${act}">${lbl}${kbd ? `<kbd>${kbd}</kbd>` : ""}</button>`).join("");
        } else if (s && s.kind === "engine") {
            $("sb-keys").querySelector(".lbl").textContent = "Keys";
            $("keys-menu").innerHTML = KEYS.slice(0, 5).map((k, i) => `<button class="mi" type="button" role="menuitem" data-key-i="${i}">${k[0]}<kbd>${k[1]}</kbd></button>`).join("") +
                `<div class="msep"></div>
                 <button class="mi" type="button" role="menuitem" data-key-a="lockMouse">Pointer Lock</button>
                 <button class="mi" type="button" role="menuitem" data-key-a="sendClipboard">Send clipboard to host</button>`;
        } else {
            $("sb-keys").querySelector(".lbl").textContent = "Keys";
            $("keys-menu").innerHTML = KEYS.map((k, i) => `<button class="mi" type="button" role="menuitem" data-key-i="${i}">${k[0]}<kbd>${k[1]}</kbd></button>`).join("") +
                `<button class="mi" type="button" role="menuitem" data-key-a="otherKey">Another key…</button>
                 <button class="mi" type="button" role="menuitem" data-key-a="lockMouse">Capture the mouse</button>
                 <button class="mi" type="button" role="menuitem" data-key-a="screenKeyboard">On-screen keyboard</button>`;
        }
    }
    function renderMonMenu(s) {
        const wrap = $("sb-mon-wrap");
        if (!s || s.kind !== "engine") { wrap.hidden = true; return; }
        const h = hosts.get(s.hostId);
        const bm = bridge(s)?.monitors?.();
        const mons = (s.monitors && s.monitors.length) ? s.monitors : (bm?.monitors?.length ? bm.monitors : (h?.engine?.monitors || []));
        const active = s.activeMonitor != null ? s.activeMonitor : (bm?.active != null ? bm.active : (Number(h?.engine?.monitor) || 0));
        wrap.hidden = false;
        $("sb-mon-lbl").textContent = `Display ${active + 1}`;
        $("mon-menu").innerHTML = `<div class="mhd">Displays</div>` + (mons.length
            ? mons.map(m => {
                const idx = Number(m.index) || 0;
                const on = idx === active;
                const nm = m.name && !/^\\\\\.\\DISPLAY/i.test(m.name) ? ` · ${m.name.length > 22 ? m.name.slice(0, 22) + "…" : m.name}` : "";
                return `<button class="mi" type="button" role="menuitemradio" aria-checked="${on}" data-switch-mon="${idx}">${on ? "● " : ""}Display ${idx + 1}${esc(nm)}<kbd>${Number(m.width) || 0}×${Number(m.height) || 0}</kbd></button>`;
            }).join("")
            : `<div class="mhd" style="text-transform:none;font-weight:400">Detecting displays…</div>`);
    }
    function renderQualMenu(s) {
        const wrap = $("sb-qual-wrap");
        if (!s || s.kind !== "engine") { wrap.hidden = true; return; }
        wrap.hidden = false;
        const p = prefs(s.hostId);
        const curCfg = bridge(s)?.getStreamConfig?.() || { videoSize: p.res || "native", aspect: p.aspect || "native", codec: p.codec || "auto", decoder: p.decoder || "webrtc", fps: String(p.fps || "60"), bitrate: String(p.bitrate || "20000"), fit: p.fit || "contain" };
        const aspectOpts = [["native", "Host native"], ["viewer", "Match this screen"], ["16:9", "16:9"], ["16:10", "16:10"], ["21:9", "21:9"]];
        const resOpts = [["native", "Native"], ["720p", "720p"], ["1080p", "1080p"], ["1440p", "1440p"], ["4k", "4K"]];
        const codecOpts = [["auto", "H.264 (default)"], ["hevc", "HEVC (H.265)"], ["av1", "AV1"]];
        const fpsOpts = [["30", "30 fps"], ["60", "60 fps"], ["120", "120 fps"]];
        const brOpts = [["10000", "10 Mbps"], ["20000", "20 Mbps"], ["40000", "40 Mbps"]];
        const fitOpts = [["contain", "Fit screen"], ["cover", "Fill screen"], ["fill", "Stretch"]];
        const decOpts = bridge(s)?.canUseWebCodecs?.() ? [["webrtc", "WebRTC (standard)"], ["webcodecs", "WebCodecs (zero-buffer)"]] : null;
        const mk = (k, opts, curVal) => opts.map(([v, lbl]) => {
            const on = String(curVal) === v;
            return `<button class="mi" type="button" role="menuitemradio" aria-checked="${on}" data-qual-k="${k}" data-qual-v="${v}">${on ? "● " : ""}${lbl}</button>`;
        }).join("");
        $("qual-menu").innerHTML =
            `<div class="mhd">Aspect ratio (auto-restores)</div>` + mk("aspect", aspectOpts, curCfg.aspect || "native") +
            `<div class="msep"></div><div class="mhd">Resolution</div>` + mk("res", resOpts, curCfg.videoSize || "native") +
            `<div class="msep"></div><div class="mhd">Codec</div>` + mk("codec", codecOpts, curCfg.codec || "auto") +
            `<div class="msep"></div><div class="mhd">Frame rate</div>` + mk("fps", fpsOpts, curCfg.fps) +
            `<div class="msep"></div><div class="mhd">Bitrate</div>` + mk("bitrate", brOpts, curCfg.bitrate) +
            `<div class="msep"></div><div class="mhd">Scaling</div>` + mk("fit", fitOpts, curCfg.fit || "contain") +
            (decOpts ? `<div class="msep"></div><div class="mhd">Decoder</div>` + mk("decoder", decOpts, curCfg.decoder || "webrtc") : "");
    }
    renderKeysMenu(null);
    const cur = () => sessions.find(x => x.sid === current);
    $("qual-menu").addEventListener("click", e => {
        const s = cur(), b = s && bridge(s); const t = e.target.closest("[data-qual-k]"); if (!t || !s) return;
        const k = t.dataset.qualK, v = t.dataset.qualV;
        const lbl = t.textContent.replace(/^●\s*/, "");
        if (k === "aspect") setPref(s.hostId, "aspect", v);
        else if (k === "res") setPref(s.hostId, "res", v);
        else if (k === "codec") setPref(s.hostId, "codec", v);
        else if (k === "decoder") setPref(s.hostId, "decoder", v);
        else if (k === "fps") setPref(s.hostId, "fps", v);
        else if (k === "bitrate") setPref(s.hostId, "bitrate", v);
        else if (k === "fit") setPref(s.hostId, "fit", v);
        if (!b?.setStreamConfig) {
            toast("Reconnect once to enable live stream settings");
        } else {
            if (k === "aspect") b.setStreamConfig({ aspect: v });
            else if (k === "res") b.setStreamConfig({ videoSize: v });
            else if (k === "codec") b.setCodec?.(v);
            else if (k === "decoder") b.setDecoder?.(v);
            else if (k === "fps") b.setStreamConfig({ fps: v });
            else if (k === "bitrate") b.setStreamConfig({ bitrate: v });
            else if (k === "fit") b.setStreamConfig({ fit: v });
            toast(lbl);
        }
        renderQualMenu(s);
        closeMenus();
        focusFrame(s);
    });
    $("mon-menu").addEventListener("click", e => {
        const s = cur(), b = s && bridge(s); const t = e.target.closest("[data-switch-mon]"); if (!t) return;
        closeMenus();
        const idx = Number(t.dataset.switchMon) || 0;
        if (b?.switchMonitor) {
            b.switchMonitor(idx);
            s.activeMonitor = idx;
            renderMonMenu(s);
            toast(`Switched to Display ${idx + 1}`);
        }
        focusFrame(s);
    });
    $("keys-menu").addEventListener("click", e => {
        const s = cur(), b = s && bridge(s); const t = e.target.closest(".mi"); if (!t) return;
        closeMenus();
        if (!b) return;
        focusFrame(s);
        if (t.dataset.keyI != null) b.sendCombo(KEYS[+t.dataset.keyI][2]);
        else if (t.dataset.keyA) b[t.dataset.keyA]?.();
    });
    function closeMenus() {
        $("keys-menu").classList.remove("open"); $("sb-keys").setAttribute("aria-expanded", "false");
        $("mon-menu").classList.remove("open"); $("sb-mon").setAttribute("aria-expanded", "false");
        $("qual-menu").classList.remove("open"); $("sb-qual").setAttribute("aria-expanded", "false");
        $("clip-menu").classList.remove("open"); $("sb-clip").setAttribute("aria-expanded", "false");
        $("quick-menu").classList.remove("open"); $("sb-add").setAttribute("aria-expanded", "false");
        const mm = $("more-menu"), mb = $("more-btn");
        if (mm) mm.classList.remove("open");
        if (mb) mb.setAttribute("aria-expanded", "false");
    }
    $("sb-mon").onclick = () => {
        const o = !$("mon-menu").classList.contains("open");
        closeMenus();
        if (o) {
            showBar();
            const s = cur();
            bridge(s)?.refreshMonitors?.();
            renderMonMenu(s);
            $("mon-menu").classList.add("open");
            $("sb-mon").setAttribute("aria-expanded", "true");
        }
    };
    $("sb-qual").onclick = () => {
        const o = !$("qual-menu").classList.contains("open");
        closeMenus();
        if (o) { showBar(); renderQualMenu(cur()); $("qual-menu").classList.add("open"); $("sb-qual").setAttribute("aria-expanded", "true"); }
    };
    $("sb-add").onclick = () => {
        const o = !$("quick-menu").classList.contains("open");
        closeMenus();
        if (o) { renderQuickMenu(); $("quick-menu").classList.add("open"); $("sb-add").setAttribute("aria-expanded", "true"); }
    };
    $("quick-menu").addEventListener("click", e => {
        const qc = e.target.closest("[data-quick-connect]");
        if (qc && !qc.disabled) { closeMenus(); connect(qc.dataset.quickConnect); return; }
        if (e.target.closest("[data-quick-home]")) { closeMenus(); hideSession(); }
    });
    $("sb-keys").onclick = () => { const o = !$("keys-menu").classList.contains("open"); closeMenus(); $("keys-menu").classList.toggle("open", o); $("sb-keys").setAttribute("aria-expanded", String(o)); };
    function renderClipMenu(s) {
        const b = s && bridge(s);
        const hostTxt = b?.getHostClipboard?.() || "";
        const snip = hostTxt ? (hostTxt.length > 26 ? hostTxt.slice(0, 26) + "…" : hostTxt).replace(/\s+/g, " ") : "Nothing received yet";
        $("clip-menu").innerHTML =
            `<div class="mhd">Clipboard sync</div>` +
            `<button class="mi" type="button" data-clip-a="send">Send browser clipboard → PC</button>` +
            `<button class="mi" type="button" data-clip-a="copy" ${hostTxt ? "" : "disabled"}>Copy PC clipboard<kbd>${esc(snip)}</kbd></button>` +
            `<div class="msep"></div>` +
            `<div class="clip-box"><textarea id="clip-ta" placeholder="Paste or type text to send to PC…">${esc(hostTxt)}</textarea>` +
            `<div class="clip-act"><button type="button" class="pri" data-clip-a="send-ta">Send to PC</button><button type="button" data-clip-a="copy-ta">Copy</button></div></div>`;
    }
    $("clip-menu").addEventListener("click", async e => {
        const t = e.target.closest("[data-clip-a]"); if (!t) return;
        const s = cur(), b = s && bridge(s); if (!b) return;
        const a = t.dataset.clipA;
        if (a === "send") {
            const ok = await b.sendClipboard?.();
            toast(ok ? "Sent browser clipboard to PC" : "Browser blocked clipboard read — paste in box below");
            if (ok) { closeMenus(); focusFrame(s); }
        } else if (a === "copy") {
            const txt = b.getHostClipboard?.() || "";
            if (txt) {
                try { await navigator.clipboard.writeText(txt); b.markClipSynced?.(); paintClip(); toast("Copied PC clipboard"); closeMenus(); focusFrame(s); }
                catch { toast("Copy from the text box below"); }
            }
        } else if (a === "send-ta") {
            const txt = $("clip-ta")?.value || "";
            if (txt && b.sendClipboardText?.(txt)) { toast("Sent text to PC clipboard"); closeMenus(); focusFrame(s); }
        } else if (a === "copy-ta") {
            const ta = $("clip-ta");
            if (ta && ta.value) {
                try { await navigator.clipboard.writeText(ta.value); b.markClipSynced?.(); paintClip(); toast("Copied to clipboard"); closeMenus(); focusFrame(s); }
                catch { ta.select(); document.execCommand("copy"); toast("Copied to clipboard"); }
            }
        }
    });
    $("sb-clip").onclick = () => {
        const o = !$("clip-menu").classList.contains("open");
        closeMenus();
        if (o) { showBar(); renderClipMenu(cur()); $("clip-menu").classList.add("open"); $("sb-clip").setAttribute("aria-expanded", "true"); }
    };
    function paintClip() {
        const s = cur(), b = s && bridge(s);
        $("sb-clip-wrap").hidden = !(b && b.hasClipboard());
        const st = b ? b.clipboardSync() : "";
        if ($("clip-dot").dataset.sync !== st) $("clip-dot").dataset.sync = st;
    }
    setInterval(() => { if (!$("session").hidden) paintClip(); }, 1500);
    $("sb-home").onclick = hideSession;
    $("sb-exit").onclick = () => current && disconnect(current);
    $("sb-full").onclick = () => { document.fullscreenElement ? exitFullscreen() : enterFullscreen(); };
    async function enterFullscreen() {
        try { await document.documentElement.requestFullscreen({ navigationUI: "hide" }); } catch { }
        try { await navigator.keyboard?.lock?.(); } catch { }
        const s = cur(); if (s) focusFrame(s);
    }
    async function exitFullscreen() { try { navigator.keyboard?.unlock?.(); } catch { } if (document.fullscreenElement) await document.exitFullscreen().catch(() => { }); const s = cur(); if (s) focusFrame(s); }
    document.addEventListener("fullscreenchange", () => {
        const fs = !!document.fullscreenElement;
        $("session").classList.toggle("fs", fs);
        $("sb-full").querySelector(".lbl").textContent = fs ? "Exit fullscreen" : "Fullscreen";
        if (fs) flashBar();
        else { clearTimeout(hideT); $("sbar").classList.remove("show"); $("edge-hint").style.opacity = 1; }
    });

    let statsTimer = null;
    function setStats(on) {
        $("statov").hidden = !on; $("sb-stats").setAttribute("aria-pressed", String(on));
        clearInterval(statsTimer); statsTimer = null;
        if (on) { paintStats(); statsTimer = setInterval(paintStats, 1000); }
    }
    async function paintStats() {
        const s = cur(), b = s && bridge(s); if (!b) return;
        let st; try { st = await b.stats(); } catch { return; }
        const n = (v, dp = 0, u = "") => v == null || !isFinite(v) ? "–" : Number(v).toFixed(dp) + u;
        $("st-lat").textContent = n(st.rttMs, 0, " ms");
        $("st-fps").textContent = n(st.fps, 0, " fps");
        $("st-br").textContent = n(st.mbps, 1, " Mbps");
        $("st-dec").textContent = n(st.decodeMs, 1, " ms");
        const tot = (st.framesDecoded || 0) + (st.framesDropped || 0);
        $("st-drop").textContent = tot ? (st.framesDropped ? n(st.framesDropped / tot * 100, 2, " %") : "0 %") : "–";
        $("st-codec").textContent = (st.codec || "–") + (st.width ? ` · ${st.width}×${st.height}` : "");
        $("st-route").textContent = routeLabel(st);
    }
    $("sb-stats").onclick = () => setStats($("statov").hidden);

    $("conn-cancel").onclick = () => { const s = cur(); if (s) disconnect(s.sid); };
    $("conn-details").onclick = () => { const s = cur(); if (!s) return; s.detailsShown = true; $("connecting").hidden = true; flashBar(); };

    // Fullscreen toolbar auto-hides until the pointer touches the top edge (docked bar stays visible outside fullscreen).
    let hideT = null;
    const isFs = () => $("session").classList.contains("fs");
    const showBar = () => {
        if (!isFs()) return;
        clearTimeout(hideT);
        const bar = $("sbar");
        if (!bar.classList.contains("show")) {
            bar.classList.add("show");
            void bar.offsetHeight;
        }
        $("edge-hint").style.opacity = 0;
    };
    const menuOpen = () => $("keys-menu").classList.contains("open") || $("mon-menu").classList.contains("open") || $("qual-menu").classList.contains("open") || $("clip-menu").classList.contains("open") || $("quick-menu").classList.contains("open");
    const barHovered = () => $("sbar").matches(":hover") || $("edge").matches(":hover") || $("edge-hint").matches(":hover");
    const hideBar = (ms = 400) => {
        if (!isFs()) return;
        clearTimeout(hideT);
        hideT = setTimeout(() => {
            if (!isFs()) return;
            if (menuOpen() || barHovered()) return hideBar(400);
            $("sbar").classList.remove("show");
            $("edge-hint").style.opacity = 1;
        }, ms);
    };
    function toggleBar() {
        if (!isFs()) return;
        if ($("sbar").classList.contains("show")) {
            clearTimeout(hideT);
            closeMenus();
            $("sbar").classList.remove("show");
            $("edge-hint").style.opacity = 1;
        } else {
            showBar();
            hideBar(3500);
        }
    }
    function flashBar() { if (!isFs()) return; showBar(); hideBar(1800); }
    const onEdgeActivity = e => { if (!e || !e.buttons) showBar(); };
    for (const ev of ["pointerenter", "mouseenter", "pointermove", "mousemove"]) {
        $("edge").addEventListener(ev, onEdgeActivity, { passive: true });
        $("edge-hint").addEventListener(ev, onEdgeActivity, { passive: true });
    }
    $("edge").addEventListener("pointerdown", () => { showBar(); hideBar(2500); });
    $("edge").addEventListener("mouseleave", () => hideBar(1200));
    $("edge-hint").addEventListener("mouseleave", () => hideBar(1200));
    $("edge-hint").addEventListener("click", () => { showBar(); hideBar(2500); });
    $("sbar").addEventListener("pointerenter", showBar);
    $("sbar").addEventListener("mouseenter", showBar);
    $("sbar").addEventListener("mouseleave", () => hideBar(400));
    $("sbar").addEventListener("focusin", showBar);
    const onWinTopEdge = e => { if (isFs() && !e.buttons && e.clientY <= 14) { showBar(); hideBar(1500); } };
    window.addEventListener("pointermove", onWinTopEdge, { passive: true });
    window.addEventListener("mousemove", onWinTopEdge, { passive: true });

    // ---------------- add a device (enroll) ----------------
    let addStep = 1, addKind = "pc", addTimer = null, addKnown = new Set(), addFound = null, addExpires = 0, addLinuxCmd = "", lastFocus = null;
    function openAdd() {
        lastFocus = document.activeElement;
        addStep = 1; addFound = null; addLinuxCmd = ""; $("add-err").hidden = true;
        addKnown = new Set(hosts.keys());
        paintAdd(); $("add").hidden = false;
        $("add-x").focus();
    }
    function paintAdd() {
        [1, 2, 3].forEach(n => $("add-" + n).hidden = n !== addStep);
        [...$("add-dots").children].forEach((d, k) => d.classList.toggle("on", k < addStep));
        $("add-kind-ps5").hidden = !userPrefs.consoles;
        if (!userPrefs.consoles && addKind === "ps5") addKind = "pc";
        $("add-kind").querySelectorAll("button").forEach(b => b.setAttribute("aria-pressed", String(b.dataset.addKind === addKind)));
        $("add-1-pc").hidden = addKind !== "pc";
        $("add-1-shell").hidden = addKind !== "shell";
        $("add-1-ps5").hidden = addKind !== "ps5";
        $("add-download").hidden = addStep !== 1;
        $("add-download").textContent = addKind === "shell" ? "Get install command" : addKind === "ps5" ? "Download Beam PS5 Setup" : "Download BeamSetup.exe";
        $("add-next").hidden = addStep !== 2 || !addFound;
        $("add-next").textContent = "Yes, it's mine";
        $("add-cancel").textContent = addStep === 3 ? "Done" : "Close";
        if (addStep === 2) {
            $("add-wait").hidden = !!addFound;
            $("add-found").hidden = !addFound;
            $("add-wait-t").textContent = addKind === "shell" ? "Run this on your Linux server" : addKind === "ps5" ? "Run Beam PS5 Setup on your PC" : "Run BeamSetup.exe on that PC";
            $("add-wait-p").textContent = addKind === "shell" ? "Paste it into SSH or the Proxmox console. This page notices when the server checks in." : addKind === "ps5" ? "Follow the wizard to import from chiaki-ng or pair with your PS5's 8-digit PIN." : "Double-click BeamSetup.exe — it auto-fills from your clipboard, or click Paste Code.";
            $("add-wait-s").textContent = addKind === "shell" ? "Waiting for the server to check in" : addKind === "ps5" ? "Waiting for your PS5 bridge to check in" : "Waiting for the PC to check in";
            $("add-cmd-wrap").hidden = (addKind !== "shell" && addKind !== "pc") || !addLinuxCmd;
            $("add-cmd").textContent = addLinuxCmd;
            $("add-copy").lastChild.textContent = addKind === "pc" ? "Copy setup code" : "Copy command";
            if (addFound) $("add-found-name").textContent = addFound.rawName;
        }
    }
    const addErr = msg => { $("add-err").hidden = !msg; $("add-err").textContent = msg || ""; };
    function closeAdd() { $("add").hidden = true; clearInterval(addTimer); addTimer = null; lastFocus?.focus?.(); lastFocus = null; }
    async function startEnroll() {
        addErr("");
        try {
            const r = await (await api("/api/beam/enroll", { method: "POST" })).json();
            addExpires = r.expires;
            if (addKind === "shell") {
                addLinuxCmd = r.linuxCmd || "";
            } else if (addKind === "ps5") {
                const a = document.createElement("a"); a.href = r.ps5Download; a.download = "Beam PS5 Setup.cmd"; document.body.appendChild(a); a.click(); a.remove();
            } else {
                addLinuxCmd = r.setupString || "";
                try { if (addLinuxCmd) await navigator.clipboard.writeText(addLinuxCmd); } catch { }
                const a = document.createElement("a"); a.href = r.download; a.download = "BeamSetup.exe"; document.body.appendChild(a); a.click(); a.remove();
            }
            addStep = 2; paintAdd();
            clearInterval(addTimer);
            const tick = async () => {
                const left = Math.max(0, addExpires - Date.now());
                $("add-left").textContent = left ? `This code works for ${Math.ceil(left / 60000)} more min.` : "The code expired. Close this and start again.";
                await loadHosts();
                const fresh = [...hosts.values()].find(h => !addKnown.has(h.id) && h.state === "pending");
                if (fresh && !addFound) { addFound = fresh; paintAdd(); }
            };
            tick(); addTimer = setInterval(tick, 3000);
        } catch (e) { addErr("Couldn't start: " + e.message); }
    }
    $("add-kind").addEventListener("click", e => {
        const b = e.target.closest("[data-add-kind]");
        if (!b) return;
        addKind = b.dataset.addKind;
        paintAdd();
    });
    $("add-copy").onclick = async () => {
        try { await navigator.clipboard.writeText(addLinuxCmd); toast("Copied install command"); } catch { toast("Select and copy the command above"); }
    };
    async function confirmDevice(id) {
        try { await api(`/api/beam/devices/${id}`, { method: "PATCH", json: { confirm: true } }); await loadHosts(); const h = hosts.get(id); if (h) loadDetail(h); return true; }
        catch (e) { toast("Couldn't confirm it: " + e.message); return false; }
    }
    $("add-download").onclick = startEnroll;
    $("add-next").onclick = async () => { if (!addFound) return; if (await confirmDevice(addFound.id)) { selected = addFound.id; view = "host"; addStep = 3; $("add-done-p").textContent = `${addFound.rawName} is ready. Connect whenever you like.`; paintAdd(); clearInterval(addTimer); render(); } };
    $("add-cancel").onclick = closeAdd;
    $("add-x").onclick = closeAdd;
    $("add").addEventListener("click", e => { if (e.target === $("add")) closeAdd(); });

    // ---------------- settings ----------------
    function openSettings() {
        lastFocus = document.activeElement;
        $("pref-consoles").setAttribute("aria-checked", String(!!userPrefs.consoles));
        $("settings").hidden = false;
        $("set-x").focus();
    }
    function closeSettings() { $("settings").hidden = true; lastFocus?.focus?.(); lastFocus = null; }
    $("set-x").onclick = closeSettings;
    $("set-done").onclick = closeSettings;
    $("settings").addEventListener("click", e => { if (e.target === $("settings")) closeSettings(); });
    $("pref-consoles").onclick = async () => {
        const next = !userPrefs.consoles;
        try {
            const r = await (await api("/api/beam/me", { method: "PATCH", json: { consoles: next } })).json();
            userPrefs = r.prefs || { consoles: next };
            $("pref-consoles").setAttribute("aria-checked", String(!!userPrefs.consoles));
            render();
        } catch (e) { toast("Couldn't save setting: " + e.message); }
    };

    // ---------------- misc actions ----------------
    let toastT = null;
    function toast(msg) { $("toast").textContent = msg; $("toast").hidden = false; clearTimeout(toastT); toastT = setTimeout(() => $("toast").hidden = true, 3500); }
    async function removeHost(id, btn) {
        if (!btn.classList.contains("armed")) { btn.classList.add("armed"); btn.textContent = "Click again to remove"; return; }
        try { await api(`/api/beam/devices/${id}`, { method: "DELETE" }); hosts.delete(id); selected = null; toast("Removed. Its Beam agent stops now."); render(); }
        catch (e) { toast("Couldn't remove it: " + String(e.message).slice(0, 120)); }
    }
    async function sleepPs5(id) {
        const h = hosts.get(id); if (!h) return;
        toast(`Putting ${nameOf(h)} in Rest Mode…`);
        const s = sessionOf(id);
        try {
            await devApi(h, "/ps5/sleep", { method: "POST", timeout: 20000 });
            if (s) endSession(s, "user");
            toast(`${nameOf(h)} is entering Rest Mode`);
            setTimeout(() => { loadDetail(h); loadHosts(); }, 3000);
        } catch (e) { toast("Couldn't put PS5 to sleep: " + e.message); }
    }
    async function renameHost(id) {
        const h = hosts.get(id); if (!h) return;
        const el = document.querySelector(".hero h1"); if (!el) return;
        el.innerHTML = `<input id="rename-in" value="${esc(h.rawName)}" maxlength="60" aria-label="Computer name" style="font:inherit;color:inherit;background:rgba(0,0,0,.3);border:0;border-radius:10px;padding:2px 8px;width:100%">`;
        const inp = $("rename-in"); inp.focus(); inp.select();
        let finished = false;
        const done = async ok => {
            if (finished) return; finished = true;
            if (ok && inp.value.trim() && inp.value.trim() !== h.rawName) {
                try { await api(`/api/beam/devices/${id}`, { method: "PATCH", json: { name: inp.value.trim() } }); h.rawName = inp.value.trim(); } catch (e) { toast("Couldn't rename: " + e.message); }
            }
            render();
        };
        inp.addEventListener("keydown", e => { if (e.key === "Enter") done(true); if (e.key === "Escape") done(false); });
        inp.addEventListener("blur", () => done(true));
    }

    document.addEventListener("auxclick", e => {
        if (e.button !== 1) return;
        const tab = e.target.closest("[data-tab]");
        if (tab && tab.dataset.tab !== "home" && tab.dataset.tab !== "all") { e.preventDefault(); disconnect(tab.dataset.tab); }
    });
    document.addEventListener("click", e => {
        const t = e.target;
        if (!t.closest("#sb-keys, #keys-menu, #sb-mon, #mon-menu, #sb-qual, #qual-menu, #sb-clip, #clip-menu, #sb-add, #quick-menu")) {
            $("keys-menu").classList.remove("open"); $("sb-keys").setAttribute("aria-expanded", "false");
            $("mon-menu").classList.remove("open"); $("sb-mon").setAttribute("aria-expanded", "false");
            $("qual-menu").classList.remove("open"); $("sb-qual").setAttribute("aria-expanded", "false");
            $("clip-menu").classList.remove("open"); $("sb-clip").setAttribute("aria-expanded", "false");
            $("quick-menu").classList.remove("open"); $("sb-add").setAttribute("aria-expanded", "false");
        }
        if (t.closest("[data-open-add]")) { openAdd(); return; }
        if (t.closest("[data-open-settings]")) { openSettings(); return; }
        const close = t.closest("[data-close]"); if (close) { e.stopPropagation(); disconnect(close.dataset.close); return; }
        const tab = t.closest("[data-tab]");
        if (tab) {
            const v = tab.dataset.tab;
            if (v === "home" || v === "all") {
                view = v === "all" ? "all" : "host";
                if (current) hideSession(); else render(true);
            } else { showSession(v); }
            return;
        }
        const c = t.closest("[data-connect]"); if (c) { connect(c.dataset.connect); return; }
        const sl = t.closest("[data-ps5-sleep]"); if (sl) { closeMenus(); sleepPs5(sl.dataset.ps5Sleep); return; }
        const cf = t.closest("[data-confirm]"); if (cf) { confirmDevice(cf.dataset.confirm); return; }
        const rn = t.closest("[data-rename]"); if (rn) { closeMenus(); renameHost(rn.dataset.rename); return; }
        const rf = t.closest("[data-refresh]"); if (rf) { closeMenus(); const h = hosts.get(rf.dataset.refresh); if (h) { h.apps = null; loadDetail(h); } loadHosts(); return; }
        const ua = t.closest("[data-update-agent]");
        if (ua) {
            closeMenus();
            api(`/api/beam/devices/${ua.dataset.updateAgent}/update`, { method: "POST" })
                .then(() => { toast("Update sent — agent will restart shortly"); setTimeout(loadHosts, 5000); })
                .catch(err => toast("Update failed: " + err.message));
            return;
        }
        const pe = t.closest("[data-plugin-engine]");
        if (pe) {
            closeMenus();
            const en = pe.dataset.enable === "1";
            const id = pe.dataset.pluginEngine;
            api(`/api/beam/devices/${id}/plugin`, { method: "POST", json: { name: "engine", enabled: en } })
                .then(() => { toast(en ? "Starting Beam Engine…" : "Stopping Beam Engine…"); setTimeout(() => { const h = hosts.get(id); if (h) loadDetail(h); }, 4000); })
                .catch(err => toast("Plugin update failed: " + err.message));
            return;
        }
        const rm = t.closest("[data-remove]"); if (rm) { removeHost(rm.dataset.remove, rm); return; }
        if (t.closest("[data-reload]")) { relayOk = null; render(); boot(); return; }
        const more = t.closest("#more-btn");
        if (more) {
            const m = $("more-menu"), o = !m.classList.contains("open");
            closeMenus();
            if (o) {
                m.classList.remove("flip");
                m.classList.add("open");
                if (m.getBoundingClientRect().left < 12) m.classList.add("flip");
                more.setAttribute("aria-expanded", "true");
            }
            return;
        }
        if (!t.closest("#more-menu")) { const m = $("more-menu"), mb = $("more-btn"); if (m) m.classList.remove("open"); if (mb) mb.setAttribute("aria-expanded", "false"); }
        const hr = t.closest("[data-host]"); if (hr) { selectHost(hr.dataset.host); return; }
        if (t.closest("#row-all")) { view = "all"; render(true); return; }
        const sb = t.closest(".seg button"); if (sb && selected != null) { setPref(selected, sb.parentElement.dataset.key, sb.dataset.v); renderHost(); return; }
        const sw = t.closest("[data-sw]");
        if (sw && selected != null) {
            const on = sw.getAttribute("aria-checked") !== "true";
            if (sw.dataset.sw === "auto") setPref(selected, "auto", on);
            if (sw.dataset.sw === "clip") { try { localStorage.setItem("clipbridge.sync", on ? "on" : "off"); } catch { } }
            sw.setAttribute("aria-checked", String(on)); return;
        }
        const ap = t.closest("[data-app]"); if (ap && selected != null) { setPref(selected, "app", Number(ap.dataset.app)); renderHost(); return; }
    });
    document.addEventListener("keydown", e => {
        if (e.ctrlKey && e.altKey && e.shiftKey && e.code === "KeyB" && isFs()) { e.preventDefault(); toggleBar(); return; }
        if ((e.key === "Enter" || e.key === " ") && e.target.matches?.("[role=button]")) { e.preventDefault(); e.target.click(); return; }
        if (e.key === "/" && !/INPUT|TEXTAREA/.test(document.activeElement.tagName) && $("session").hidden && $("add").hidden && $("settings").hidden) { e.preventDefault(); $("q").focus(); }
        if (e.key === "Escape") { if (!$("add").hidden) closeAdd(); else if (!$("settings").hidden) closeSettings(); else closeMenus(); }
    });
    $("q").addEventListener("input", renderSide);
    function selectHost(id) {
        const changedView = view !== "host";
        selected = id; view = "host"; store.set("beam.selected", id);
        const h = hosts.get(id); if (h && !h.detail) loadDetail(h);
        render(changedView);
    }

    // ---------------- auto-connect (once per tab) ----------------
    function maybeAutoConnect() {
        let first = false;
        try { first = !sessionStorage.getItem("beam.autoconnected"); sessionStorage.setItem("beam.autoconnected", "1"); } catch { }
        if (!first) return;
        const h = sortedHosts().find(x => prefs(x.id).auto && (x.state === "ok" || x.state === "warn"));
        if (!h) return;
        let n = 3;
        const tick = () => {
            if (n <= 0) { $("banner").innerHTML = ""; clearInterval(timer); connect(h.id); return; }
            $("banner").innerHTML = `<div class="banner glass countdown">${ic("lightning")}<span class="tx"><b>Connecting to ${esc(nameOf(h))} in ${n}…</b><span>You turned on "Connect when Beam opens".</span></span><button class="btn" type="button" id="auto-cancel">Cancel</button></div>`;
            $("auto-cancel").onclick = () => { clearInterval(timer); $("banner").innerHTML = ""; };
            n--;
        };
        const go = async () => { if (!h.apps) await loadDetail(h); tick(); };
        const timer = setInterval(tick, 1000);
        go();
    }

    // ---------------- big screens (matched to Den: zoom #root, keep #session at 1:1) ----------------
    const baseDpr = window.devicePixelRatio || 1;
    function fitScreen() {
        const userZoom = (window.devicePixelRatio || 1) / baseDpr;
        const w = window.innerWidth * userZoom, h = window.innerHeight * userZoom;
        const z = w <= 820 ? 1 : Math.max(1, Math.min(2, w / 1800, h / 1100));
        const r = Math.round(z * 100) / 100;
        $("root").style.zoom = r === 1 ? "" : String(r);
        document.documentElement.style.setProperty("--z", String(r));
        placeTabLens(false);
    }
    fitScreen();
    addEventListener("resize", () => { fitScreen(); }, { passive: true });
    if (typeof ResizeObserver !== "undefined" && $("tabs")) new ResizeObserver(() => placeTabLens(false)).observe($("tabs"));
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(() => placeTabLens(false));

    // ---------------- liquid glass edge refraction on floating tab capsule (Chromium) ----------------
    const canRefract = !!window.chrome && CSS.supports("backdrop-filter", "url(#a) blur(1px)");
    if (canRefract) {
        const defs = document.querySelector("#lg-defs defs"), NS = "http://www.w3.org/2000/svg";
        let lgN = 0;
        const mapFor = (w, h, r, depth) => {
            const c = document.createElement("canvas"); c.width = w; c.height = h;
            const ctx = c.getContext("2d"), img = ctx.createImageData(w, h), d = img.data;
            const cx = w / 2, cy = h / 2, hx = w / 2 - r, hy = h / 2 - r;
            for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) {
                const px0 = x + .5 - cx, py0 = y + .5 - cy, qx = Math.abs(px0) - hx, qy = Math.abs(py0) - hy;
                let dist, nx = 0, ny = 0;
                if (qx > 0 && qy > 0) { const l = Math.hypot(qx, qy); dist = r - l; nx = qx / l * Math.sign(px0); ny = qy / l * Math.sign(py0); }
                else if (qx > qy) { dist = r - qx; nx = Math.sign(px0); } else { dist = r - qy; ny = Math.sign(py0); }
                const t = Math.max(0, 1 - dist / depth), m = t * t * (3 - 2 * t);
                const i = (y * w + x) * 4;
                d[i] = 128 - nx * m * 127; d[i + 1] = 128 - ny * m * 127; d[i + 2] = 128; d[i + 3] = 255;
            }
            ctx.putImageData(img, 0, 0); return c.toDataURL();
        };
        const lensify = el => {
            const w = Math.round(el.offsetWidth), h = Math.round(el.offsetHeight);
            if (w < 8 || h < 8) return;
            const key = w + "x" + h; if (el._lgKey === key) return; el._lgKey = key;
            const r = Math.min(parseFloat(getComputedStyle(el).borderTopLeftRadius) || 0, w / 2, h / 2);
            const depth = Math.max(8, Math.min(20, Math.min(w, h) / 2.2));
            const scale = depth * 1.75;
            const id = el._lgId || (el._lgId = "lg" + (lgN++));
            let f = document.getElementById(id);
            if (!f) { f = document.createElementNS(NS, "filter"); f.id = id; defs.appendChild(f); }
            f.setAttribute("x", 0); f.setAttribute("y", 0); f.setAttribute("width", w); f.setAttribute("height", h);
            f.setAttribute("filterUnits", "userSpaceOnUse"); f.setAttribute("color-interpolation-filters", "sRGB");
            f.innerHTML = `<feImage href="${mapFor(w, h, r, depth)}" x="0" y="0" width="${w}" height="${h}" result="m" preserveAspectRatio="none"/>`
                + `<feDisplacementMap in="SourceGraphic" in2="m" scale="${scale.toFixed(1)}" xChannelSelector="R" yChannelSelector="G"/>`;
            const v = `url(#${id}) blur(var(--gl-blur)) saturate(var(--gl-sat)) brightness(var(--gl-bright))`;
            el.style.backdropFilter = v; el.style.webkitBackdropFilter = v;
        };
        const ro = new ResizeObserver(es => es.forEach(e => lensify(e.target)));
        document.querySelectorAll(".glass.refract").forEach(el => ro.observe(el));
    }

    // ---------------- boot ----------------
    window.__beam = { enterFullscreen, exitFullscreen }; // used by bridge.js inside the stream frame
    async function boot() {
        try { CFG = await (await fetch("config.json", { cache: "no-store" })).json(); } catch { CFG = {}; }
        if (CFG.title) { document.title = CFG.title; $("brand-name").textContent = CFG.title; $("m-brand-name").textContent = CFG.title; $("sb-brand").textContent = CFG.title; }
        try {
            const r = await (await api("/api/beam/me")).json();
            me = r.email;
            if (r.prefs) userPrefs = { ...userPrefs, ...r.prefs };
        } catch (e) { relayOk = e.status === 401 ? "auth" : false; render(); return; }
        await loadHosts();
        const h = hosts.get(selected); if (h) loadDetail(h);
        for (const x of hosts.values()) if (x.id !== selected && !x.apps) loadDetail(x);
        maybeAutoConnect();
    }
    setInterval(() => { if (document.visibilityState === "visible" && relayOk !== "auth") loadHosts(); }, 20000);
    render();
    boot();
})();
