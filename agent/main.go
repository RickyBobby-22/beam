// beam-agent: runs on each device. Keeps an outbound WebSocket to beam-hub, verifies every request's
// Cloudflare Access token against the PC's owner, forwards an allow-list of Beam Engine / PS5 bridge API calls
// to localhost (127.0.0.1 only), and supervises Beam Engine. No dependencies beyond the Go standard library.
package main

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

const version = "0.5.1"

type Config struct {
	BeamURL     string   `json:"beamUrl"`
	DeviceID    string   `json:"deviceId"`
	Token       string   `json:"token"`
	Owner       string   `json:"owner"`
	Kind        string   `json:"kind,omitempty"` // "pc" (default), "shell", or "ps5"
	Plugins     []string `json:"plugins,omitempty"`
	AccessTeam  string   `json:"accessTeam"`
	AccessAud   string   `json:"accessAud"`
	PathPrefix  string   `json:"pathPrefix"`
	PS5Port     int      `json:"ps5Port,omitempty"`
	InsecureDev bool     `json:"insecureDev,omitempty"` // only when the server runs without Cloudflare Access (local tests)
}

func main() {
	if len(os.Args) < 2 {
		if runtime.GOOS == "windows" {
			_ = runTray()
			return
		}
		fmt.Println("usage: beam-agent install|run|tray|turn|uninstall|version [flags]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	dir := fs.String("dir", defaultDir(), "install folder (holds agent.json and plugins)")
	beamURL := fs.String("url", "", "Beam URL (install)")
	code := fs.String("code", "", "one-time enrollment code (install)")
	name := fs.String("name", hostname(), "computer name shown in Beam (install)")
	kind := fs.String("kind", "pc", "device kind: pc, shell, or ps5 (install)")
	ps5Port := fs.Int("ps5-port", 47801, "local port for PS5 bridge (install)")
	_ = fs.Parse(os.Args[2:])
	var err error
	switch cmd {
	case "install":
		err = install(*dir, *beamURL, *code, *name, *kind, *ps5Port)
	case "run":
		err = run(*dir)
	case "tray":
		err = runTray()
	case "turn":
		err = turn(*dir)
	case "uninstall":
		err = runUninstall(*dir)
	case "version":
		fmt.Println(version)
	default:
		err = fmt.Errorf("unknown command %q", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func defaultDir() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("ProgramData"), "Beam")
	}
	return "/var/lib/beam-agent"
}
func hostname() string { h, _ := os.Hostname(); return h }

func loadConfig(dir string) (*Config, error) {
	b, err := os.ReadFile(filepath.Join(dir, "agent.json"))
	if err != nil {
		return nil, fmt.Errorf("not installed (no agent.json in %s)", dir)
	}
	var c Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	if c.PS5Port == 0 {
		c.PS5Port = 47801
	}
	if c.Kind == "" {
		c.Kind = "pc"
	}
	// Beam Engine is built-in for all PC devices.
	if c.Kind == "pc" {
		hasEngine := false
		for _, p := range c.Plugins {
			if p == "engine" {
				hasEngine = true
				break
			}
		}
		if !hasEngine {
			c.Plugins = append(c.Plugins, "engine")
		}
	}
	return &c, nil
}

// ---------------- install ----------------
func install(dir, beamURL, code, name, kind string, ps5Port int) error {
	if beamURL == "" || code == "" {
		return errors.New("-url and -code are required")
	}
	if kind != "ps5" && kind != "shell" {
		kind = "pc"
	}
	beamURL = strings.TrimRight(beamURL, "/")
	osInfo := runtime.GOOS + " " + osVersion()
	if kind == "ps5" {
		osInfo = "PlayStation 5 via " + hostname()
	} else if kind == "shell" {
		osInfo = linuxPrettyOS()
	}
	body, _ := json.Marshal(map[string]string{"code": code, "name": name, "kind": kind, "os": osInfo})
	resp, err := http.Post(beamURL+"/agent/enroll", "application/json", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("couldn't reach Beam: %w", err)
	}
	defer resp.Body.Close()
	var r struct {
		DeviceID, Token, Owner, AccessTeam, AccessAud, PathPrefix, Error string
	}
	_ = json.NewDecoder(resp.Body).Decode(&r)
	if resp.StatusCode != 200 {
		return fmt.Errorf("Beam refused the enrollment: %s", r.Error)
	}
	var plugins []string
	if kind == "pc" {
		plugins = []string{"engine"}
	}
	c := Config{BeamURL: beamURL, DeviceID: r.DeviceID, Token: r.Token, Owner: strings.ToLower(r.Owner), Kind: kind, Plugins: plugins, AccessTeam: r.AccessTeam,
		AccessAud: r.AccessAud, PathPrefix: r.PathPrefix, PS5Port: ps5Port, InsecureDev: r.AccessTeam == ""}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	cb, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "agent.json"), cb, 0o600); err != nil {
		return err
	}
	out, _ := json.Marshal(map[string]string{"deviceId": c.DeviceID, "owner": c.Owner, "kind": c.Kind})
	fmt.Println(string(out))
	return nil
}

func linuxPrettyOS() string {
	b, err := os.ReadFile("/etc/os-release")
	if err == nil {
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "PRETTY_NAME=") {
				return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), "\"'") + " (" + runtime.GOARCH + ")"
			}
		}
	}
	return runtime.GOOS + " " + runtime.GOARCH
}

func osVersion() string {
	if runtime.GOOS != "windows" {
		return runtime.GOARCH
	}
	out, err := exec.Command("cmd", "/c", "ver").Output()
	if err != nil {
		return runtime.GOARCH
	}
	return strings.TrimSpace(string(out))
}

// ---------------- local PS5 bridge ----------------
func (c *Config) ps5URL(p string) string {
	return fmt.Sprintf("http://127.0.0.1:%d%s", c.PS5Port, p)
}

func supervisePS5Bridge(dir string, c *Config) {
	self, _ := os.Executable()
	name := "beam-ps5-bridge"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(dir, name)
	if _, err := os.Stat(exe); err != nil {
		exe = filepath.Join(filepath.Dir(self), name)
	}
	backoff := time.Second
	for {
		if _, err := os.Stat(exe); err != nil {
			log.Printf("PS5 bridge not found at %s", exe)
			time.Sleep(30 * time.Second)
			continue
		}
		cmd := exec.Command(exe, "serve", "-dir", dir, "-port", fmt.Sprintf("%d", c.PS5Port), "-agent", self)
		cmd.Dir = dir
		start := time.Now()
		err := cmd.Run()
		log.Printf("PS5 bridge exited (%v); restarting", err)
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		time.Sleep(backoff)
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

// ---------------- turn (ICE/TURN credentials for Beam Engine & PS5 bridge) ----------------
func turn(dir string) error {
	c, err := loadConfig(dir)
	if err != nil {
		return err
	}
	req, _ := http.NewRequest("GET", c.BeamURL+"/agent/turn", nil)
	req.Header.Set("Authorization", "Bearer "+c.Token)
	cl := &http.Client{Timeout: 15 * time.Second}
	r, err := cl.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	var j struct {
		IceServers []struct {
			URLs       any    `json:"urls"`
			Username   string `json:"username"`
			Credential string `json:"credential"`
		} `json:"iceServers"`
	}
	if err := json.NewDecoder(r.Body).Decode(&j); err != nil {
		return err
	}
	type out struct {
		URLs       []string `json:"urls"`
		Username   string   `json:"username,omitempty"`
		Credential string   `json:"credential,omitempty"`
	}
	port53 := regexp.MustCompile(`:53(\?|$)`)
	res := []out{}
	for _, s := range j.IceServers {
		var urls []string
		switch u := s.URLs.(type) {
		case string:
			urls = []string{u}
		case []any:
			for _, x := range u {
				if xs, ok := x.(string); ok {
					urls = append(urls, xs)
				}
			}
		}
		keep := []string{}
		for _, u := range urls {
			if !port53.MatchString(u) {
				keep = append(keep, u)
			}
		}
		if len(keep) > 0 {
			res = append(res, out{keep, s.Username, s.Credential})
		}
	}
	b, _ := json.Marshal(res)
	os.Stdout.Write(b)
	return nil
}

// ---------------- run ----------------
func run(dir string) error {
	c, err := loadConfig(dir)
	if err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(dir, "agent.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		if st, _ := lf.Stat(); st != nil && st.Size() > 5<<20 {
			lf.Truncate(0)
		}
		log.SetOutput(io.MultiWriter(os.Stderr, lf))
	}
	log.Printf("beam-agent %s starting (device %s, kind %s, owner %s)", version, c.DeviceID, c.Kind, c.Owner)
	if c.Kind == "ps5" {
		go supervisePS5Bridge(dir, c)
	}
	ps := newPluginSupervisor(dir, c)
	ps.sync()
	if c.Kind == "pc" {
		if self, err := os.Executable(); err == nil {
			go syncTrayBinary(self)
		}
		startLocalAPI(dir, c, ps)
	}
	go func() {
		// Periodic background self-update check (every 6 hours; also triggerable on demand from beam-hub).
		t := time.NewTicker(6 * time.Hour)
		defer t.Stop()
		for range t.C {
			if checkSelfUpdate(c, ps) {
				relaunchAndExit(ps)
			}
		}
	}()
	v := newVerifier(c)
	backoff := time.Second
	for {
		start := time.Now()
		err := session(c, v, ps)
		if errors.Is(err, errRevoked) {
			log.Printf("Beam removed this computer; stopping.")
			return err
		}
		log.Printf("disconnected from Beam: %v", err)
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		time.Sleep(backoff)
		if backoff < time.Minute {
			backoff *= 2
		}
	}
}

var errRevoked = errors.New("revoked")

// capabilities lists what this agent offers ("desktop", "shell", "ps5"); beam-hub shows only matching actions.
func capabilities(c *Config) []string {
	if c.Kind == "ps5" {
		return []string{"ps5"}
	}
	if c.Kind == "shell" {
		return []string{"shell"}
	}
	return []string{"desktop"}
}

type wsConn struct {
	conn net.Conn
	br   *bufio.Reader
	mu   sync.Mutex
}

func dialWS(c *Config) (*wsConn, error) {
	u, err := url.Parse(c.BeamURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	var conn net.Conn
	d := &net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}
	if u.Scheme == "https" {
		if !strings.Contains(host, ":") {
			host += ":443"
		}
		conn, err = tls.DialWithDialer(d, "tcp", host, &tls.Config{ServerName: u.Hostname()})
	} else {
		if !strings.Contains(host, ":") {
			host += ":80"
		}
		conn, err = d.Dial("tcp", host)
	}
	if err != nil {
		return nil, err
	}
	keyb := make([]byte, 16)
	rand.Read(keyb)
	key := base64.StdEncoding.EncodeToString(keyb)
	req := "GET " + strings.TrimRight(u.Path, "/") + "/agent/connect HTTP/1.1\r\nHost: " + u.Host + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n" +
		"Sec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\nAuthorization: Bearer " + c.Token + "\r\nUser-Agent: beam-agent/" + version + "\r\n\r\n"
	if _, err := conn.Write([]byte(req)); err != nil {
		conn.Close()
		return nil, err
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		conn.Close()
		return nil, err
	}
	if resp.StatusCode != 101 {
		conn.Close()
		if resp.StatusCode == 401 {
			return nil, errRevoked
		}
		return nil, fmt.Errorf("Beam answered HTTP %d", resp.StatusCode)
	}
	h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(h[:]) {
		conn.Close()
		return nil, errors.New("bad websocket handshake")
	}
	return &wsConn{conn: conn, br: br}, nil
}

func (w *wsConn) send(v any) error {
	payload, _ := json.Marshal(v)
	w.mu.Lock()
	defer w.mu.Unlock()
	var hdr []byte
	n := len(payload)
	switch {
	case n < 126:
		hdr = []byte{0x81, 0x80 | byte(n)}
	case n < 65536:
		hdr = []byte{0x81, 0x80 | 126, byte(n >> 8), byte(n)}
	default:
		hdr = make([]byte, 10)
		hdr[0], hdr[1] = 0x81, 0x80|127
		binary.BigEndian.PutUint64(hdr[2:], uint64(n))
	}
	mask := make([]byte, 4)
	rand.Read(mask)
	masked := make([]byte, n)
	for i := range payload {
		masked[i] = payload[i] ^ mask[i&3]
	}
	w.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	_, err := w.conn.Write(append(append(hdr, mask...), masked...))
	return err
}

func (w *wsConn) read() ([]byte, error) {
	msg := make([]byte, 0)
	for {
		w.conn.SetReadDeadline(time.Now().Add(70 * time.Second)) // the server pings every 20 s
		h := make([]byte, 2)
		if _, err := io.ReadFull(w.br, h); err != nil {
			return nil, err
		}
		fin, op := h[0]&0x80 != 0, h[0]&0x0f
		n := uint64(h[1] & 0x7f)
		if n == 126 {
			b := make([]byte, 2)
			if _, err := io.ReadFull(w.br, b); err != nil {
				return nil, err
			}
			n = uint64(binary.BigEndian.Uint16(b))
		} else if n == 127 {
			b := make([]byte, 8)
			if _, err := io.ReadFull(w.br, b); err != nil {
				return nil, err
			}
			n = binary.BigEndian.Uint64(b)
		}
		if n > 16<<20 || uint64(len(msg))+n > 16<<20 {
			return nil, errors.New("frame too large")
		}
		p := make([]byte, n)
		if _, err := io.ReadFull(w.br, p); err != nil {
			return nil, err
		}
		switch op {
		case 0x8:
			return nil, errors.New("closed by Beam")
		case 0x9, 0xA:
			continue
		}
		msg = append(msg, p...)
		if fin {
			return msg, nil
		}
	}
}

type inMsg struct {
	T       string            `json:"t"`
	ID      string            `json:"id"`
	Method  string            `json:"method"`
	Path    string            `json:"path"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
	JWT     string            `json:"jwt"`
	Data    string            `json:"data"`
	Cols    int               `json:"cols"`
	Rows    int               `json:"rows"`
	Action  string            `json:"action"`
	Name    string            `json:"name"`
}

func session(c *Config, v *verifier, ps *pluginSupervisor) error {
	w, err := dialWS(c)
	if err != nil {
		return err
	}
	defer w.conn.Close()
	log.Printf("connected to Beam")
	setActiveSession(true, func() { _ = w.conn.Close() })
	defer setActiveSession(false, nil)
	var shellsMu sync.Mutex
	shells := map[string]*ptySession{}
	defer func() {
		shellsMu.Lock()
		for _, p := range shells {
			p.Close()
		}
		shellsMu.Unlock()
	}()
	go func() {
		if c.Kind == "ps5" {
			w.send(map[string]any{"t": "hello", "version": version, "kind": "ps5", "caps": capabilities(c), "name": "PlayStation 5"})
			return
		}
		if c.Kind == "shell" {
			w.send(map[string]any{"t": "hello", "version": version, "kind": "shell", "caps": capabilities(c), "name": hostname()})
			return
		}
		w.send(map[string]any{"t": "hello", "version": version, "caps": capabilities(c), "name": hostname()})
	}()
	for {
		raw, err := w.read()
		if err != nil {
			return err
		}
		var m inMsg
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		switch m.T {
		case "ping":
			w.send(map[string]string{"t": "pong"})
		case "revoked":
			return errRevoked
		case "update":
			go func(m inMsg) {
				if err := v.check(m.JWT); err != nil {
					log.Printf("refused update: %v", err)
					return
				}
				if checkSelfUpdate(c, ps) {
					relaunchAndExit(ps)
				}
			}(m)
		case "plugin":
			go func(m inMsg) {
				if err := v.check(m.JWT); err != nil {
					log.Printf("refused plugin change: %v", err)
					return
				}
				if err := ps.setPlugin(m.Name, m.Action == "enable"); err != nil {
					log.Printf("plugin %s %s failed: %v", m.Action, m.Name, err)
				}
			}(m)
		case "req":
			go handleReq(c, v, w, m)
		case "shell_open":
			go func(m inMsg) {
				if c.Kind != "shell" {
					w.send(map[string]any{"t": "shell_close", "id": m.ID, "error": "shell not enabled on this device"})
					return
				}
				if err := v.check(m.JWT); err != nil {
					log.Printf("refused shell: %v", err)
					w.send(map[string]any{"t": "shell_close", "id": m.ID, "error": "This device only accepts its owner."})
					return
				}
				p, err := startShellPTY(m.Cols, m.Rows, c.InsecureDev)
				if err != nil {
					w.send(map[string]any{"t": "shell_close", "id": m.ID, "error": err.Error()})
					return
				}
				shellsMu.Lock()
				shells[m.ID] = p
				shellsMu.Unlock()
				w.send(map[string]any{"t": "shell_opened", "id": m.ID})
				buf := make([]byte, 8192)
				for {
					n, err := p.master.Read(buf)
					if n > 0 {
						w.send(map[string]any{"t": "shell_data", "id": m.ID, "data": base64.StdEncoding.EncodeToString(buf[:n])})
					}
					if err != nil {
						break
					}
				}
				_ = p.cmd.Wait()
				shellsMu.Lock()
				delete(shells, m.ID)
				shellsMu.Unlock()
				p.Close()
				w.send(map[string]any{"t": "shell_close", "id": m.ID})
			}(m)
		case "shell_in":
			shellsMu.Lock()
			p := shells[m.ID]
			shellsMu.Unlock()
			if p != nil {
				if b, err := base64.StdEncoding.DecodeString(m.Data); err == nil && len(b) > 0 {
					_, _ = p.master.Write(b)
				}
			}
		case "shell_resize":
			shellsMu.Lock()
			p := shells[m.ID]
			shellsMu.Unlock()
			if p != nil {
				p.Resize(m.Cols, m.Rows)
			}
		case "shell_close":
			shellsMu.Lock()
			p := shells[m.ID]
			delete(shells, m.ID)
			shellsMu.Unlock()
			if p != nil {
				p.Close()
			}
		}
	}
}

// Only these Beam Engine calls may come from Beam.
var allowed = []struct {
	method string
	re     *regexp.Regexp
}{
	{"GET", regexp.MustCompile(`^/api/engine/stats$`)},
	{"POST", regexp.MustCompile(`^/api/engine/offer$`)},
}

// Only these PS5 bridge calls may come from Beam. Pairing/keys stay local.
var allowedPS5 = []struct {
	method string
	re     *regexp.Regexp
}{
	{"GET", regexp.MustCompile(`^/api/ps5/(status|ice)$`)},
	{"POST", regexp.MustCompile(`^/api/ps5/(wake|sleep|webrtc|stop)$`)},
	{"DELETE", regexp.MustCompile(`^/api/ps5/webrtc$`)},
}

var proxyClient = &http.Client{
	Timeout: 60 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

func allowedCall(kind, method, p string) bool {
	if kind == "shell" {
		return false
	}
	list := allowed
	if kind == "ps5" {
		list = allowedPS5
	}
	for _, a := range list {
		if (a.method == "*" || a.method == method) && a.re.MatchString(p) {
			return true
		}
	}
	return false
}

func handleReq(c *Config, v *verifier, w *wsConn, m inMsg) {
	fail := func(status int, msg string) {
		w.send(map[string]any{"t": "res", "id": m.ID, "status": status, "headers": map[string]string{"content-type": "application/json"}})
		b, _ := json.Marshal(map[string]string{"error": msg})
		w.send(map[string]any{"t": "data", "id": m.ID, "chunk": base64.StdEncoding.EncodeToString(b)})
		w.send(map[string]any{"t": "end", "id": m.ID})
	}
	if err := v.check(m.Headers["cf-access-jwt-assertion"]); err != nil {
		log.Printf("refused request: %v", err)
		fail(403, "This computer only accepts its owner.")
		return
	}
	lowPath := strings.ToLower(m.Path)
	if strings.Contains(lowPath, "..") || strings.Contains(lowPath, "%2e") || strings.Contains(lowPath, "%2f") || strings.Contains(lowPath, "\\") {
		fail(400, "bad path")
		return
	}
	u, err := url.Parse(m.Path)
	if err != nil || path.Clean(u.Path) != u.Path || !strings.HasPrefix(u.Path, c.PathPrefix+"/api/") {
		fail(400, "bad path")
		return
	}
	apiPath := strings.TrimPrefix(u.Path, c.PathPrefix)
	if !allowedCall(c.Kind, m.Method, apiPath) {
		fail(403, "not allowed from Beam")
		return
	}
	body, _ := base64.StdEncoding.DecodeString(m.Body)
	var targetURL string
	if c.Kind == "ps5" {
		q := ""
		if u.RawQuery != "" {
			q = "?" + u.RawQuery
		}
		targetURL = c.ps5URL(apiPath + q)
	} else {
		targetURL = "http://127.0.0.1:47810/api/" + strings.TrimPrefix(apiPath, "/api/engine/")
	}
	req, err := http.NewRequest(m.Method, targetURL, bytes.NewReader(body))
	if err != nil {
		fail(400, "bad request")
		return
	}
	for _, h := range []string{"content-type", "accept"} {
		if val := m.Headers[h]; val != "" {
			req.Header.Set(h, val)
		}
	}
	if localToken != "" {
		req.Header.Set("Authorization", "Bearer "+localToken)
	}
	resp, err := proxyClient.Do(req)
	if err != nil {
		if c.Kind == "ps5" {
			fail(502, "PS5 bridge isn't answering on this computer")
		} else {
			fail(502, "Beam Engine isn't answering on this computer")
		}
		return
	}
	defer resp.Body.Close()
	hdr := map[string]string{}
	for _, k := range []string{"Content-Type", "Location", "ETag"} {
		if val := resp.Header.Get(k); val != "" {
			hdr[strings.ToLower(k)] = val
		}
	}
	if links := resp.Header.Values("Link"); len(links) > 0 {
		hdr["link"] = strings.Join(links, ", ")
	}
	w.send(map[string]any{"t": "res", "id": m.ID, "status": resp.StatusCode, "headers": hdr})
	buf := make([]byte, 32<<10)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			w.send(map[string]any{"t": "data", "id": m.ID, "chunk": base64.StdEncoding.EncodeToString(buf[:n])})
		}
		if err != nil {
			break
		}
	}
	w.send(map[string]any{"t": "end", "id": m.ID})
}

// ---------------- Cloudflare Access JWT check (rule 5: only the owner) ----------------
type verifier struct {
	c       *Config
	mu      sync.Mutex
	keys     map[string]*rsa.PublicKey
	fetched  time.Time
	certsURL string
}

func newVerifier(c *Config) *verifier { return &verifier{c: c, keys: map[string]*rsa.PublicKey{}} }

func (v *verifier) refresh() error {
	u := v.certsURL
	if u == "" {
		u = "https://" + v.c.AccessTeam + ".cloudflareaccess.com/cdn-cgi/access/certs"
	}
	client := &http.Client{Timeout: 15 * time.Second}
	r, err := client.Get(u)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return fmt.Errorf("certs endpoint returned HTTP %d", r.StatusCode)
	}
	var j struct {
		Keys []struct{ Kid, N, E, Kty string } `json:"keys"`
	}
	if err := json.NewDecoder(r.Body).Decode(&j); err != nil {
		return err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range j.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	v.keys, v.fetched = keys, time.Now()
	return nil
}

func (v *verifier) check(token string) error {
	if v.c.InsecureDev {
		return nil
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return errors.New("no access token")
	}
	hb, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	pb, err2 := base64.RawURLEncoding.DecodeString(parts[1])
	sig, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	if err1 != nil || err2 != nil || err3 != nil {
		return errors.New("malformed token")
	}
	var h struct{ Alg, Kid string }
	var p struct {
		Aud   any    `json:"aud"`
		Iss   string `json:"iss"`
		Exp   int64  `json:"exp"`
		Nbf   int64  `json:"nbf"`
		Email string `json:"email"`
	}
	if json.Unmarshal(hb, &h) != nil || json.Unmarshal(pb, &p) != nil || h.Alg != "RS256" {
		return errors.New("unsupported token")
	}
	v.mu.Lock()
	key := v.keys[h.Kid]
	if key == nil || time.Since(v.fetched) > time.Hour {
		if err := v.refresh(); err != nil {
			v.mu.Unlock()
			return fmt.Errorf("couldn't fetch Cloudflare keys: %w", err)
		}
		key = v.keys[h.Kid]
	}
	v.mu.Unlock()
	if key == nil {
		return errors.New("unknown signing key")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig) != nil {
		return errors.New("bad signature")
	}
	now := time.Now().Unix()
	if p.Exp < now-30 || (p.Nbf != 0 && p.Nbf > now+30) {
		return errors.New("token expired")
	}
	if p.Iss != "https://"+v.c.AccessTeam+".cloudflareaccess.com" {
		return errors.New("wrong issuer")
	}
	audOK := false
	switch a := p.Aud.(type) {
	case string:
		audOK = a == v.c.AccessAud
	case []any:
		for _, x := range a {
			if s, _ := x.(string); s == v.c.AccessAud {
				audOK = true
			}
		}
	}
	if !audOK {
		return errors.New("token for another app")
	}
	if !strings.EqualFold(p.Email, v.c.Owner) {
		return fmt.Errorf("%s is not this computer's owner", p.Email)
	}
	return nil
}
