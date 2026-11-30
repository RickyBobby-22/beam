#!/usr/bin/env node
// beam-hub: accounts (Cloudflare Access / Google), devices, enrollment, agent tunnels, Moonlight API proxy.
// Zero dependencies (Node >= 20). See docs/v2-design.md for the security rules this follows.
"use strict";
const http = require("node:http");
const crypto = require("node:crypto");
const fs = require("node:fs");
const path = require("node:path");

// ---------------- config ----------------
const env = (k, d) => process.env[k] ?? d;
const CFG = {
    port: Number(env("BEAM_PORT", 8183)),
    bind: env("BEAM_BIND", "127.0.0.1"),
    dataDir: env("BEAM_DATA", path.join(__dirname, "data")),
    webDir: env("BEAM_WEB", path.join(__dirname, "..", "web", "dist")),
    moonlightDir: env("BEAM_MOONLIGHT_STATIC", path.join(__dirname, "moonlight-static")),
    ps5Dir: env("BEAM_PS5_STATIC", path.join(__dirname, "ps5-static")),
    shellDir: env("BEAM_SHELL_STATIC", path.join(__dirname, "shell-static")),
    engineDir: env("BEAM_ENGINE_STATIC", env("BEAM_ENGINE_WEB", path.join(__dirname, "..", "engine", "web"))),
    filesDir: env("BEAM_FILES", path.join(__dirname, "files")), // agent exe etc. for the installer
    publicUrl: env("BEAM_PUBLIC_URL", "http://127.0.0.1:8183"),
    accessTeam: env("BEAM_ACCESS_TEAM", ""),       // e.g. "myteam" -> myteam.cloudflareaccess.com
    accessAud: env("BEAM_ACCESS_AUD", ""),         // the Beam Access app's AUD tag
    devTrustHeader: env("BEAM_DEV_TRUST_EMAIL_HEADER", "") === "1", // tests only: trust a plain email header
    turnKeyId: env("BEAM_TURN_KEY_ID", ""),
    turnToken: env("BEAM_TURN_TOKEN", ""),
    turnBitrateCapKbps: Number(env("BEAM_MAX_BITRATE_KBPS", 40000)),
};
if (!CFG.devTrustHeader && (!CFG.accessTeam || !CFG.accessAud)) {
    console.error("Set BEAM_ACCESS_TEAM and BEAM_ACCESS_AUD (or BEAM_DEV_TRUST_EMAIL_HEADER=1 for local tests).");
    process.exit(1);
}
fs.mkdirSync(CFG.dataDir, { recursive: true });
const ADMIN_KEY_FILE = path.join(CFG.dataDir, "admin.key");
if (!fs.existsSync(ADMIN_KEY_FILE)) fs.writeFileSync(ADMIN_KEY_FILE, crypto.randomBytes(32).toString("hex"), { mode: 0o600 });
const ADMIN_KEY = fs.readFileSync(ADMIN_KEY_FILE, "utf8").trim();

// ---------------- store (one JSON file, written atomically) ----------------
const DB_FILE = path.join(CFG.dataDir, "beam.json");
let db = { users: {}, devices: {}, enroll: {}, audit: [] };
try { db = { ...db, ...JSON.parse(fs.readFileSync(DB_FILE, "utf8")) }; } catch { }
let saveTimer = null;
function flushSave() {
    clearTimeout(saveTimer);
    saveTimer = null;
    const tmp = DB_FILE + ".tmp";
    fs.writeFileSync(tmp, JSON.stringify(db, null, 1), { mode: 0o600 });
    fs.renameSync(tmp, DB_FILE);
}
function save() {
    clearTimeout(saveTimer);
    saveTimer = setTimeout(() => { try { flushSave(); } catch (e) { console.error("save failed:", e); } }, 200);
}
for (const sig of ["SIGTERM", "SIGINT"]) {
    process.on(sig, () => { try { flushSave(); } catch {} process.exit(0); });
}
const sha256 = s => crypto.createHash("sha256").update(s).digest("hex");
const rid = (n = 16) => crypto.randomBytes(n).toString("hex");
function audit(entry) {
    db.audit.push({ at: Date.now(), ...entry });
    if (db.audit.length > 5000) db.audit.splice(0, db.audit.length - 5000);
    save();
}
function pruneEnroll() {
    const now = Date.now();
    for (const [k, v] of Object.entries(db.enroll)) if (v.expires < now || v.used) delete db.enroll[k];
}

// ---------------- Cloudflare Access JWT ----------------
let jwks = { keys: [], fetched: 0 };
async function accessKeys(force = false) {
    if (!force && Date.now() - jwks.fetched < 3600_000 && jwks.keys.length) return jwks.keys;
    const r = await fetch(`https://${CFG.accessTeam}.cloudflareaccess.com/cdn-cgi/access/certs`);
    if (!r.ok) throw new Error("jwks " + r.status);
    const j = await r.json();
    jwks = { keys: j.keys || [], fetched: Date.now() };
    return jwks.keys;
}
const b64url = s => Buffer.from(s.replace(/-/g, "+").replace(/_/g, "/"), "base64");
async function verifyAccessJwt(token) {
    const parts = String(token || "").split(".");
    if (parts.length !== 3) return null;
    let header, payload;
    try { header = JSON.parse(b64url(parts[0])); payload = JSON.parse(b64url(parts[1])); } catch { return null; }
    if (header.alg !== "RS256") return null;
    let keys = await accessKeys();
    let jwk = keys.find(k => k.kid === header.kid);
    if (!jwk) { keys = await accessKeys(true); jwk = keys.find(k => k.kid === header.kid); }
    if (!jwk) return null;
    const ok = crypto.verify("RSA-SHA256", Buffer.from(parts[0] + "." + parts[1]), crypto.createPublicKey({ key: jwk, format: "jwk" }), b64url(parts[2]));
    if (!ok) return null;
    const now = Math.floor(Date.now() / 1000);
    const aud = Array.isArray(payload.aud) ? payload.aud : [payload.aud];
    if (!aud.includes(CFG.accessAud)) return null;
    if (payload.iss !== `https://${CFG.accessTeam}.cloudflareaccess.com`) return null;
    if (!payload.exp || payload.exp < now - 30 || (payload.nbf && payload.nbf > now + 30)) return null;
    if (!payload.email) return null;
    return { email: String(payload.email).toLowerCase(), jwt: token };
}
async function currentUser(req) {
    if (CFG.devTrustHeader) {
        const e = req.headers["x-beam-dev-email"];
        return e ? { email: String(e).toLowerCase(), jwt: "dev" } : null;
    }
    const token = req.headers["cf-access-jwt-assertion"] || cookie(req, "CF_Authorization");
    try { return await verifyAccessJwt(token); } catch (e) { console.warn("access verify failed:", e.message); return null; }
}
function cookie(req, name) {
    const m = String(req.headers.cookie || "").match(new RegExp("(?:^|;\\s*)" + name + "=([^;]+)"));
    if (!m) return null;
    try { return decodeURIComponent(m[1]); } catch { return null; }
}

// ---------------- HTTP helpers ----------------
const PUBLIC_ORIGIN = (() => { try { return new URL(CFG.publicUrl).origin; } catch { return ""; } })();
const SEC_HEADERS = {
    "X-Content-Type-Options": "nosniff",
    "Referrer-Policy": "same-origin",
    "X-Frame-Options": "SAMEORIGIN",
    "Cache-Control": "no-store",
    "Content-Security-Policy": "default-src 'self'; script-src 'self' 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; font-src 'self' https://fonts.gstatic.com; img-src 'self' data: blob:; connect-src 'self' wss: ws: https://rtc.live.cloudflare.com; frame-ancestors 'self'",
};
function validOrigin(req) {
    const orig = req.headers.origin;
    if (!orig) return true;
    return orig === PUBLIC_ORIGIN || (CFG.devTrustHeader && /^https?:\/\/(127\.0\.0\.1|localhost)(:\d+)?$/.test(orig));
}
function send(res, status, body, type = "application/json; charset=utf-8", extra = {}) {
    const buf = Buffer.isBuffer(body) ? body : Buffer.from(typeof body === "string" ? body : JSON.stringify(body));
    res.writeHead(status, { ...SEC_HEADERS, "Content-Type": type, "Content-Length": buf.length, ...extra });
    res.end(buf);
}
const json = (res, status, obj) => send(res, status, obj);
async function readBody(req, max = 1 << 20) {
    const chunks = []; let n = 0;
    for await (const c of req) { n += c.length; if (n > max) throw Object.assign(new Error("too large"), { status: 413 }); chunks.push(c); }
    return Buffer.concat(chunks);
}
const MIME = { ".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".json": "application/json", ".svg": "image/svg+xml", ".png": "image/png", ".wasm": "application/wasm", ".webmanifest": "application/manifest+json", ".ico": "image/x-icon", ".cmd": "application/octet-stream", ".exe": "application/octet-stream" };
function serveFile(res, root, rel, extra = {}) {
    const full = path.resolve(root, "." + path.posix.normalize("/" + rel));
    if (!full.startsWith(path.resolve(root) + path.sep)) return send(res, 404, { error: "not found" });
    fs.readFile(full, (err, data) => {
        if (err) return send(res, 404, { error: "not found" });
        send(res, 200, data, MIME[path.extname(full).toLowerCase()] || "application/octet-stream", extra);
    });
}

// ---------------- minimal WebSocket server (RFC 6455, text frames) ----------------
function wsAccept(req, socket, head) {
    const key = req.headers["sec-websocket-key"];
    if (!key) { socket.destroy(); return null; }
    const accept = crypto.createHash("sha1").update(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").digest("base64");
    socket.write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n");
    socket.setNoDelay(true);
    socket.setKeepAlive(true, 30_000);
    const ws = { socket, onmessage: null, onclose: null, closed: false };
    let buf = Buffer.alloc(0), frag = [], fragBytes = 0;
    const onData = d => {
        buf = Buffer.concat([buf, d]);
        while (buf.length >= 2) {
            const fin = buf[0] & 0x80, op = buf[0] & 0x0f, masked = buf[1] & 0x80;
            let len = buf[1] & 0x7f, off = 2;
            if (len === 126) { if (buf.length < 4) return; len = buf.readUInt16BE(2); off = 4; }
            else if (len === 127) { if (buf.length < 10) return; len = Number(buf.readBigUInt64BE(2)); off = 10; }
            if (len > 16 << 20) { socket.destroy(); return; }
            const need = off + (masked ? 4 : 0) + len;
            if (buf.length < need) return;
            let payload = buf.subarray(off + (masked ? 4 : 0), need);
            if (masked) { const m = buf.subarray(off, off + 4); payload = Buffer.from(payload); for (let i = 0; i < payload.length; i++) payload[i] ^= m[i & 3]; }
            buf = buf.subarray(need);
            if (op === 0x8) { wsClose(ws); return; }
            if (op === 0x9) { wsFrame(ws, 0xA, payload); continue; }
            if (op === 0xA) continue;
            if (op === 0x1 || op === 0x2 || op === 0x0) {
                fragBytes += payload.length;
                if (fragBytes > 16 << 20) { socket.destroy(); return; }
                frag.push(payload);
                if (fin) { const msg = Buffer.concat(frag).toString("utf8"); frag = []; fragBytes = 0; try { ws.onmessage && ws.onmessage(msg); } catch (e) { console.warn("ws handler:", e); } }
            }
        }
    };
    socket.on("data", onData);
    socket.on("close", () => wsClose(ws));
    socket.on("error", () => wsClose(ws));
    if (head && head.length) process.nextTick(() => onData(head));
    return ws;
}
function wsFrame(ws, op, payload) {
    if (ws.closed) return;
    const len = payload.length;
    const head = len < 126 ? Buffer.from([0x80 | op, len]) : len < 65536 ? Buffer.from([0x80 | op, 126, len >> 8, len & 255]) : (() => { const h = Buffer.alloc(10); h[0] = 0x80 | op; h[1] = 127; h.writeBigUInt64BE(BigInt(len), 2); return h; })();
    ws.socket.write(Buffer.concat([head, payload]));
}
const wsSend = (ws, obj) => wsFrame(ws, 0x1, Buffer.from(JSON.stringify(obj)));
function wsClose(ws) { if (ws.closed) return; ws.closed = true; try { ws.socket.end(Buffer.from([0x88, 0])); } catch { } ws.socket.destroy(); ws.onclose && ws.onclose(); }

// ---------------- agents ----------------
const agents = new Map(); // deviceId -> { ws, pending: Map(id -> handlers), info, since }
function agentOnline(id) { return agents.has(id); }
function agentRequest(deviceId, { method, path: p, headers, body }, onHead, onData, onEnd) {
    const a = agents.get(deviceId);
    if (!a) return false;
    const id = rid(8);
    const timer = setTimeout(() => { const h = a.pending.get(id); if (h) { a.pending.delete(id); h.onEnd(new Error("timeout")); } }, 120_000);
    a.pending.set(id, { onHead, onData, onEnd: err => { clearTimeout(timer); onEnd(err); } });
    wsSend(a.ws, { t: "req", id, method, path: p, headers, body: body && body.length ? body.toString("base64") : "" });
    return true;
}

// ---------------- TURN (Cloudflare Realtime) ----------------
async function iceServers() {
    if (!CFG.turnKeyId || !CFG.turnToken) return [{ urls: ["stun:stun.cloudflare.com:3478"] }];
    const r = await fetch(`https://rtc.live.cloudflare.com/v1/turn/keys/${CFG.turnKeyId}/credentials/generate-ice-servers`, {
        method: "POST", headers: { Authorization: `Bearer ${CFG.turnToken}`, "Content-Type": "application/json" }, body: JSON.stringify({ ttl: 43200 }),
    });
    if (!r.ok) throw new Error("turn " + r.status);
    const j = await r.json();
    const list = j.iceServers ? (Array.isArray(j.iceServers) ? j.iceServers : [j.iceServers]) : [];
    return list.map(s => ({ ...s, urls: [].concat(s.urls || []).filter(u => !/:53(\?|$)/.test(u)) })).filter(s => s.urls.length);
}

// ---------------- device views ----------------
// Capabilities: what a device's agent offers. The UI only shows actions for these.
const CAPS = ["desktop", "shell", "ps5"];
const defaultCaps = kind => kind === "ps5" ? ["ps5"] : kind === "shell" ? ["shell"] : ["desktop"]; // agents before 0.3.0 don't report any
const deviceCaps = d => Array.isArray(d.caps) && d.caps.length ? d.caps : defaultCaps(d.kind);
function deviceView(d) {
    const a = agents.get(d.id);
    return {
        id: d.id, name: d.name, kind: d.kind || "pc", capabilities: deviceCaps(d), confirmed: !!d.confirmed, created: d.created, lastSeen: a ? Date.now() : d.lastSeen || null,
        online: !!a, os: d.os || null, hostId: (a && a.info && a.info.hostId) || d.hostId || null, agentVersion: (a && a.info && a.info.version) || d.agentVersion || null,
    };
}
const userDevices = email => Object.values(db.devices).filter(d => d.owner === email);
function ownedDevice(email, id) { const d = db.devices[id]; return d && d.owner === email ? d : null; }
function userPrefs(email) {
    const u = db.users[email] || {};
    const p = u.prefs || {};
    return {
        consoles: typeof p.consoles === "boolean" ? p.consoles : userDevices(email).some(d => d.kind === "ps5"),
    };
}

// ---------------- setup scripts & binary manifest ----------------
const AGENT_VERSION = "0.4.4";
const shaCache = new Map();
function fileSha256(name, fallback) {
    try {
        const full = path.join(CFG.filesDir, name);
        const st = fs.statSync(full);
        const c = shaCache.get(full);
        if (c && c.mtimeMs === st.mtimeMs && c.size === st.size) return c.sha;
        const sha = sha256(fs.readFileSync(full));
        shaCache.set(full, { mtimeMs: st.mtimeMs, size: st.size, sha });
        return sha;
    } catch { return fallback; }
}
function buildManifest() {
    const entry = file => { const s = fileSha256(file, ""); return s ? { file, sha256: s } : null; };
    const agent = {}, engine = {}, ps5 = {};
    const add = (map, key, file) => { const e = entry(file); if (e) map[key] = e; };
    add(agent, "windows-amd64", "beam-agent.exe");
    add(agent, "linux-amd64", "beam-agent-linux-amd64");
    add(agent, "linux-arm64", "beam-agent-linux-arm64");
    add(engine, "windows-amd64", "beam-engine.exe");
    add(engine, "linux-amd64", "beam-engine-linux-amd64");
    add(ps5, "windows-amd64", "beam-ps5-bridge.exe");
    return { agentVersion: AGENT_VERSION, agent, plugins: { engine, ps5 } };
}
function setupScript(code) {
    const tpl = fs.readFileSync(path.join(CFG.filesDir, "Beam Setup.cmd"), "utf8");
    const agentSha = fileSha256("beam-agent.exe", "__BEAM_AGENT_SHA256__");
    return tpl.replace(/__BEAM_URL__/g, CFG.publicUrl).replace(/__BEAM_ENROLL_CODE__/g, code).replace(/__BEAM_AGENT_SHA256__/g, agentSha);
}
function ps5SetupScript(code) {
    const tpl = fs.readFileSync(path.join(CFG.filesDir, "Beam PS5 Setup.cmd"), "utf8");
    const agentSha = fileSha256("beam-agent.exe", "");
    const bridgeSha = fileSha256("beam-ps5-bridge.exe", "");
    return tpl
        .replace(/__BEAM_URL__/g, CFG.publicUrl)
        .replace(/__BEAM_ENROLL_CODE__/g, code)
        .replace(/__BEAM_AGENT_SHA256__/g, agentSha)
        .replace(/__BEAM_PS5_BRIDGE_SHA256__/g, bridgeSha);
}
function linuxInstallScript(code) {
    const tpl = fs.readFileSync(path.join(CFG.filesDir, "install-linux.sh"), "utf8");
    return tpl
        .replace(/__BEAM_URL__/g, CFG.publicUrl)
        .replace(/__BEAM_ENROLL_CODE__/g, code)
        .replace(/__BEAM_AGENT_AMD64_SHA256__/g, fileSha256("beam-agent-linux-amd64", ""))
        .replace(/__BEAM_AGENT_ARM64_SHA256__/g, fileSha256("beam-agent-linux-arm64", ""));
}

// ---------------- routes ----------------
const PROXY_REQ_HEADERS = ["content-type", "accept"];
const PROXY_RES_TYPES = /^(application\/json|application\/sdp|application\/trickle-ice-sdpfrag|text\/plain|image\/(png|jpeg|webp))\b/i;

async function handle(req, res) {
    const url = new URL(req.url, "http://x");
    const p = url.pathname;

    if (p === "/healthz") return json(res, 200, { ok: true });

    // ---- agent endpoints (no Access; Beam tokens/codes) ----
    if (p === "/agent/enroll" && req.method === "POST") {
        let body; try { body = JSON.parse(await readBody(req, 16 << 10)); } catch { return json(res, 400, { error: "bad json" }); }
        pruneEnroll();
        const e = db.enroll[sha256(String(body.code || ""))];
        if (!e) return json(res, 403, { error: "This setup link has expired or was already used. Download Beam Setup again from Beam." });
        e.used = true;
        const id = rid(8), token = rid(32);
        const kind = body.kind === "ps5" ? "ps5" : body.kind === "shell" ? "shell" : "pc";
        db.devices[id] = {
            id, owner: e.owner, kind, name: String(body.name || (kind === "ps5" ? "PlayStation 5" : kind === "shell" ? "Linux Server" : "New PC")).slice(0, 60), os: String(body.os || "").slice(0, 80),
            tokenHash: sha256(token), created: Date.now(), confirmed: false, lastSeen: null,
        };
        audit({ type: "enrolled", device: id, user: e.owner, ip: req.headers["cf-connecting-ip"] || null });
        save();
        return json(res, 200, { deviceId: id, token, owner: e.owner, accessTeam: CFG.accessTeam, accessAud: CFG.accessAud, pathPrefix: `/d/${id}`, beamUrl: CFG.publicUrl });
    }
    if (p === "/agent/turn" && req.method === "GET") {
        const d = deviceByToken(req); if (!d) return json(res, 401, { error: "unknown device" });
        try { return json(res, 200, { iceServers: await iceServers() }); } catch (e) { return json(res, 502, { error: e.message }); }
    }
    if (p === "/agent/manifest" && req.method === "GET") {
        const d = deviceByToken(req); if (!d) return json(res, 401, { error: "unknown device" });
        return json(res, 200, buildManifest());
    }
    if (p === "/agent/install.sh" && req.method === "GET") {
        pruneEnroll();
        const code = url.searchParams.get("code") || "";
        const e = db.enroll[sha256(code)];
        if (!e) return send(res, 403, "echo 'This install link expired or was already used. Generate a new one in Beam.' >&2; exit 1\n", "text/plain; charset=utf-8");
        try { return send(res, 200, linuxInstallScript(code), "text/plain; charset=utf-8"); }
        catch { return send(res, 500, "echo 'Linux installer not available on this hub.' >&2; exit 1\n", "text/plain; charset=utf-8"); }
    }
    if (p.startsWith("/agent/files/") && req.method === "GET") {
        // The installer downloads the agent with its (not yet used) enrollment code.
        pruneEnroll();
        const e = db.enroll[sha256(url.searchParams.get("code") || "")];
        if (!e && !deviceByToken(req)) return json(res, 403, { error: "expired" });
        const name = p.slice("/agent/files/".length);
        if (!/^[\w.-]+$/.test(name)) return json(res, 404, { error: "not found" });
        return serveFile(res, CFG.filesDir, name);
    }

    // ---- admin (VPS shell only): create an enrollment code for a user. The secret lives in data/admin.key (mode 600).
    // The device still has to be confirmed by that user in Beam.
    if (p === "/admin/enroll" && req.method === "POST") {
        const keyBuf = Buffer.from(String(req.headers["x-beam-admin-key"] || ""));
        const adminBuf = Buffer.from(ADMIN_KEY);
        if (!ADMIN_KEY || keyBuf.length !== adminBuf.length || !crypto.timingSafeEqual(keyBuf, adminBuf)) return json(res, 403, { error: "no" });
        let body; try { body = JSON.parse(await readBody(req, 4096)); } catch { return json(res, 400, { error: "bad json" }); }
        const email = String(body.email || "").toLowerCase();
        if (!/^[^@\s]+@[^@\s]+$/.test(email)) return json(res, 400, { error: "email" });
        pruneEnroll();
        const code = rid(12);
        db.enroll[sha256(code)] = { owner: email, expires: Date.now() + 15 * 60_000, used: false, byAdmin: true };
        audit({ type: "admin-enroll-code", user: email });
        if (body.rawCode === true) return json(res, 200, { code });
        return send(res, 200, setupScript(code), "application/octet-stream");
    }

    // ---- everything else needs a signed-in user ----
    if (req.method !== "GET" && req.method !== "HEAD" && !validOrigin(req)) {
        return json(res, 403, { error: "Cross-origin request rejected." });
    }
    const user = await currentUser(req);
    if (!user) return json(res, 401, { error: "Sign in through Cloudflare Access first." });
    if (!db.users[user.email]) { db.users[user.email] = { created: Date.now() }; save(); }

    if (p === "/api/beam/me" && req.method === "GET") return json(res, 200, { email: user.email, prefs: userPrefs(user.email) });
    if (p === "/api/beam/me" && req.method === "PATCH") {
        let body; try { body = JSON.parse(await readBody(req, 4096)); } catch { return json(res, 400, { error: "bad json" }); }
        db.users[user.email].prefs = db.users[user.email].prefs || {};
        if (typeof body.consoles === "boolean") db.users[user.email].prefs.consoles = body.consoles;
        save();
        return json(res, 200, { email: user.email, prefs: userPrefs(user.email) });
    }
    if (p === "/api/beam/devices" && req.method === "GET") return json(res, 200, { devices: userDevices(user.email).map(deviceView), latestAgentVersion: AGENT_VERSION });
    if (p === "/api/beam/enroll" && req.method === "POST") {
        pruneEnroll();
        const code = rid(12);
        db.enroll[sha256(code)] = { owner: user.email, expires: Date.now() + 15 * 60_000, used: false };
        save();
        return json(res, 200, {
            code, expires: Date.now() + 15 * 60_000,
            download: `/api/beam/setup/${code}/Beam%20Setup.cmd`,
            ps5Download: `/api/beam/setup/${code}/Beam%20PS5%20Setup.cmd`,
            linuxCmd: `curl -fsSL "${CFG.publicUrl}/agent/install.sh?code=${code}" | sudo sh`,
        });
    }
    let m;
    if ((m = p.match(/^\/api\/beam\/setup\/([0-9a-f]{24})\/Beam(?: |%20)Setup\.cmd$/)) && req.method === "GET") {
        pruneEnroll();
        const e = db.enroll[sha256(m[1])];
        if (!e || e.owner !== user.email) return json(res, 403, { error: "This download link expired. Start again from Add a device." });
        return send(res, 200, setupScript(m[1]), "application/octet-stream", { "Content-Disposition": 'attachment; filename="Beam Setup.cmd"' });
    }
    if ((m = p.match(/^\/api\/beam\/setup\/([0-9a-f]{24})\/Beam(?: |%20)PS5(?: |%20)Setup\.cmd$/)) && req.method === "GET") {
        pruneEnroll();
        const e = db.enroll[sha256(m[1])];
        if (!e || e.owner !== user.email) return json(res, 403, { error: "This download link expired. Start again from Add a device." });
        return send(res, 200, ps5SetupScript(m[1]), "application/octet-stream", { "Content-Disposition": 'attachment; filename="Beam PS5 Setup.cmd"' });
    }
    if ((m = p.match(/^\/api\/beam\/devices\/([0-9a-f]{16})$/))) {
        const d = ownedDevice(user.email, m[1]); if (!d) return json(res, 404, { error: "not found" });
        if (req.method === "PATCH") {
            let body; try { body = JSON.parse(await readBody(req, 4096)); } catch { return json(res, 400, { error: "bad json" }); }
            if (body.confirm === true && !d.confirmed) { d.confirmed = true; audit({ type: "confirmed", device: d.id, user: user.email }); }
            if (typeof body.name === "string" && body.name.trim()) d.name = body.name.trim().slice(0, 60);
            save(); return json(res, 200, deviceView(d));
        }
        if (req.method === "DELETE") {
            delete db.devices[d.id]; audit({ type: "removed", device: d.id, user: user.email });
            const a = agents.get(d.id); if (a) { wsSend(a.ws, { t: "revoked" }); wsClose(a.ws); }
            save(); return json(res, 200, { ok: true });
        }
    }
    if ((m = p.match(/^\/api\/beam\/devices\/([0-9a-f]{16})\/activity$/))) {
        const d = ownedDevice(user.email, m[1]); if (!d) return json(res, 404, { error: "not found" });
        return json(res, 200, { activity: db.audit.filter(x => x.device === d.id).slice(-50).reverse() });
    }
    if ((m = p.match(/^\/api\/beam\/devices\/([0-9a-f]{16})\/update$/)) && req.method === "POST") {
        const d = ownedDevice(user.email, m[1]); if (!d) return json(res, 404, { error: "not found" });
        if (!d.confirmed) return json(res, 403, { error: "Confirm this device first." });
        const a = agents.get(d.id); if (!a) return json(res, 503, { error: "Agent is offline" });
        wsSend(a.ws, { t: "update", jwt: user.jwt });
        audit({ type: "update-requested", device: d.id, user: user.email });
        return json(res, 200, { ok: true });
    }
    if ((m = p.match(/^\/api\/beam\/devices\/([0-9a-f]{16})\/plugin$/)) && req.method === "POST") {
        const d = ownedDevice(user.email, m[1]); if (!d) return json(res, 404, { error: "not found" });
        if (!d.confirmed) return json(res, 403, { error: "Confirm this device first." });
        const a = agents.get(d.id); if (!a) return json(res, 503, { error: "Agent is offline" });
        let body; try { body = JSON.parse(await readBody(req, 4096)); } catch { return json(res, 400, { error: "bad json" }); }
        if (!["engine", "ps5"].includes(body.name)) return json(res, 400, { error: "unknown plugin" });
        wsSend(a.ws, { t: "plugin", action: body.enabled ? "enable" : "disable", name: body.name, jwt: user.jwt });
        audit({ type: "plugin", device: d.id, user: user.email, plugin: body.name, enabled: !!body.enabled });
        return json(res, 200, { ok: true });
    }

    // ---- per-device Moonlight pages + API ----
    if ((m = p.match(/^\/d\/([0-9a-f]{16})(\/.*)?$/))) {
        const d = ownedDevice(user.email, m[1]);
        if (!d) return json(res, 404, { error: "not found" });
        if (!d.confirmed) return json(res, 403, { error: "Confirm this computer in Beam first." });
        const rest = m[2] || "/";
        if (rest === "/config.js") return send(res, 200, `window.__CONFIG_JS__ = ${JSON.stringify({ path_prefix: `/d/${d.id}` })}`, "text/javascript; charset=utf-8");
        if (rest === "/api/engine/ice" && req.method === "GET") {
            try { return json(res, 200, { iceServers: await iceServers() }); }
            catch { return json(res, 200, { iceServers: [{ urls: ["stun:stun.cloudflare.com:3478"] }] }); }
        }
        if (!rest.startsWith("/api/")) {
            // Static stream pages and assets, from Beam's pinned copy (never from the device).
            const rel = rest === "/" ? "index.html" : rest.slice(1);
            if (rel === "beam/bridge.js") return serveFile(res, CFG.webDir, "bridge.js");
            if (rel === "engine" || rel === "engine/" || rel === "engine/index.html") return serveFile(res, CFG.engineDir, "index.html");
            const staticDir = d.kind === "ps5" ? CFG.ps5Dir : d.kind === "shell" ? CFG.shellDir : CFG.moonlightDir;
            return serveFile(res, staticDir, rel);
        }
        if (!agentOnline(d.id)) return json(res, 503, { error: `${d.name} is offline (its Beam agent isn't connected).` });
        const body = await readBody(req, 1 << 20).catch(() => null);
        if (body === null) return json(res, 413, { error: "too large" });
        const headers = {};
        for (const h of PROXY_REQ_HEADERS) if (req.headers[h]) headers[h] = String(req.headers[h]);
        headers["cf-access-jwt-assertion"] = user.jwt; // the agent verifies this itself (rule 5)
        const apiPath = `/d/${d.id}${rest}${url.search}`;
        if (req.method === "POST" && (rest.startsWith("/api/host/stream/webrtc") || rest.startsWith("/api/ps5/webrtc") || rest === "/api/engine/offer")) audit({ type: "stream", device: d.id, user: user.email, ip: req.headers["cf-connecting-ip"] || null });
        let headSent = false;
        const ok = agentRequest(d.id, { method: req.method, path: apiPath, headers, body },
            head => {
                if (headSent || res.writableEnded) return;
                const status = head.status >= 100 && head.status <= 599 ? head.status : 502;
                const type = String(head.headers["content-type"] || "application/json");
                const out = { ...SEC_HEADERS, "Content-Type": PROXY_RES_TYPES.test(type) ? type : "application/octet-stream" };
                if (head.headers.location) out.Location = String(head.headers.location).startsWith(`/d/${d.id}/`) ? head.headers.location : `/d/${d.id}/api/invalid`;
                if (head.headers.etag) out.ETag = String(head.headers.etag);
                if (head.headers.link && rest.startsWith("/api/host/stream/")) out.Link = String(head.headers.link);
                res.writeHead(status, out); headSent = true; if (res.flushHeaders) res.flushHeaders();
            },
            chunk => { if (headSent && !res.writableEnded) res.write(chunk); },
            err => { if (res.writableEnded) return; if (!headSent) json(res, 502, { error: err ? err.message : "agent error" }); else res.end(); });
        if (!ok) return json(res, 503, { error: "offline" });
        req.on("close", () => { /* the agent request times out on its own */ });
        return;
    }

    // ---- the Beam UI ----
    if (req.method === "GET") {
        const rel = p === "/" ? "index.html" : p.slice(1);
        return serveFile(res, CFG.webDir, rel);
    }
    return json(res, 404, { error: "not found" });
}

function deviceByToken(req) {
    const t = String(req.headers.authorization || "").replace(/^Bearer\s+/i, "");
    if (!t) return null;
    const h = sha256(t);
    return Object.values(db.devices).find(d => crypto.timingSafeEqual(Buffer.from(d.tokenHash), Buffer.from(h))) || null;
}

// ---------------- server ----------------
const server = http.createServer((req, res) => {
    handle(req, res).catch(e => { console.error(e); if (!res.headersSent) json(res, e.status || 500, { error: e.status ? e.message : "server error" }); else res.end(); });
});
server.on("upgrade", async (req, socket, head) => {
    const url = new URL(req.url, "http://x");
    const sm = url.pathname.match(/^\/d\/([0-9a-f]{16})\/shell\/ws$/);
    if (sm) {
        // Strict Origin check prevents Cross-Site WebSocket Hijacking (CSWSH) via CF_Authorization cookie.
        if (!req.headers.origin || !validOrigin(req)) {
            socket.write("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n"); socket.destroy(); return;
        }
        const user = await currentUser(req).catch(() => null);
        if (!user) { socket.write("HTTP/1.1 401 Unauthorized\r\nConnection: close\r\n\r\n"); socket.destroy(); return; }
        const d = ownedDevice(user.email, sm[1]);
        if (!d || !d.confirmed || !deviceCaps(d).includes("shell")) { socket.write("HTTP/1.1 403 Forbidden\r\nConnection: close\r\n\r\n"); socket.destroy(); return; }
        const a = agents.get(d.id);
        if (!a) { socket.write("HTTP/1.1 503 Service Unavailable\r\nConnection: close\r\n\r\n"); socket.destroy(); return; }
        const bws = wsAccept(req, socket, head); if (!bws) return;
        const sid = rid(8);
        const cols = Number(url.searchParams.get("cols")) || 80;
        const rows = Number(url.searchParams.get("rows")) || 24;
        a.shells.set(sid, bws);
        audit({ type: "shell", device: d.id, user: user.email, ip: req.headers["cf-connecting-ip"] || null });
        wsSend(a.ws, { t: "shell_open", id: sid, jwt: user.jwt, cols, rows });
        const shPing = setInterval(() => wsFrame(bws, 0x9, Buffer.alloc(0)), 30_000);
        bws.onmessage = raw => {
            let m; try { m = JSON.parse(raw); } catch { return; }
            if (m.t === "in" && typeof m.data === "string") wsSend(a.ws, { t: "shell_in", id: sid, data: m.data });
            else if (m.t === "resize") wsSend(a.ws, { t: "shell_resize", id: sid, cols: m.cols | 0, rows: m.rows | 0 });
        };
        bws.onclose = () => {
            clearInterval(shPing);
            if (a.shells.delete(sid)) wsSend(a.ws, { t: "shell_close", id: sid });
        };
        return;
    }
    if (url.pathname !== "/agent/connect") { socket.destroy(); return; }
    const d = deviceByToken(req);
    if (!d) { socket.write("HTTP/1.1 401 Unauthorized\r\nConnection: close\r\n\r\n"); socket.destroy(); return; }
    const ws = wsAccept(req, socket, head); if (!ws) return;
    const old = agents.get(d.id); if (old) wsClose(old.ws);
    const a = { ws, pending: new Map(), shells: new Map(), info: {}, since: Date.now(), lastPong: Date.now() };
    agents.set(d.id, a);
    d.lastSeen = Date.now(); save();
    console.log(`agent connected: ${d.id} (${d.name})`);
    const ping = setInterval(() => {
        if (Date.now() - a.lastPong > 65_000) { console.warn(`agent ping timeout: ${d.id}`); wsClose(ws); return; }
        wsSend(ws, { t: "ping" });
    }, 20_000);
    ws.onmessage = raw => {
        a.lastPong = Date.now();
        let msg; try { msg = JSON.parse(raw); } catch { return; }
        if (msg.t === "pong") return;
        if (msg.t === "hello") {
            a.info = { hostId: msg.hostId || null, version: String(msg.version || "").slice(0, 32) };
            if (msg.hostId) d.hostId = msg.hostId;
            if (msg.version) d.agentVersion = a.info.version;
            if (Array.isArray(msg.caps)) { const caps = [...new Set(msg.caps.filter(c => CAPS.includes(c)))]; if (caps.length) d.caps = caps; }
            if (msg.name && !d.renamed) d.name = d.name || String(msg.name).slice(0, 60);
            save();
        } else if (msg.t === "res") { const h = a.pending.get(msg.id); if (h) h.onHead({ status: msg.status | 0 || 502, headers: msg.headers || {} }); }
        else if (msg.t === "data") { const h = a.pending.get(msg.id); if (h) h.onData(Buffer.from(msg.chunk || "", "base64")); }
        else if (msg.t === "end") { const h = a.pending.get(msg.id); if (h) { a.pending.delete(msg.id); h.onEnd(msg.error ? new Error(msg.error) : null); } }
        else if (msg.t === "shell_opened") { const b = a.shells.get(msg.id); if (b) wsSend(b, { t: "opened" }); }
        else if (msg.t === "shell_data") { const b = a.shells.get(msg.id); if (b) wsSend(b, { t: "data", data: msg.data || "" }); }
        else if (msg.t === "shell_close") { const b = a.shells.get(msg.id); if (b) { a.shells.delete(msg.id); wsSend(b, { t: "close", error: msg.error || "" }); wsClose(b); } }
    };
    ws.onclose = () => {
        clearInterval(ping);
        if (agents.get(d.id) === a) agents.delete(d.id);
        for (const h of a.pending.values()) h.onEnd(new Error("agent disconnected"));
        for (const b of a.shells.values()) { wsSend(b, { t: "close", error: "Agent disconnected" }); wsClose(b); }
        a.shells.clear();
        if (db.devices[d.id]) { db.devices[d.id].lastSeen = Date.now(); save(); }
        console.log(`agent disconnected: ${d.id}`);
    };
});
server.listen(CFG.port, CFG.bind, () => console.log(`beam-hub on http://${CFG.bind}:${CFG.port} (public ${CFG.publicUrl})`));
