package main

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pion/rtcp"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
)

const bridgeVersion = "0.1.0"

func defaultDir() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(os.Getenv("ProgramData"), "Beam", "ps5")
	}
	return "/var/lib/beam-ps5"
}

func main() {
	if len(os.Args) < 2 {
		fmt.Println("usage: beam-ps5-bridge serve|import-chiaki|pair|probe|version [flags]")
		os.Exit(2)
	}
	cmd := os.Args[1]
	fs := flag.NewFlagSet(cmd, flag.ExitOnError)
	dir := fs.String("dir", defaultDir(), "config folder (holds ps5.json and agent.json)")
	port := fs.Int("port", 47801, "local HTTP port (127.0.0.1 only)")
	agentExe := fs.String("agent", "", "path to beam-agent executable (for TURN credentials)")
	hostOverride := fs.String("host", "", "PS5 IP address (pair / import-chiaki / probe)")
	accountIDB64 := fs.String("account-id", "", "PSN Account ID in base64 (pair)")
	pinStr := fs.String("pin", "", "8-digit Remote Play PIN from PS5 Settings (pair)")
	_ = fs.Parse(os.Args[2:])

	switch cmd {
	case "version":
		fmt.Println(bridgeVersion)
	case "import-chiaki":
		if err := importChiaki(*dir, *hostOverride); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	case "pair":
		if err := pairPS5(*dir, *hostOverride, *accountIDB64, *pinStr); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	case "probe":
		res, ok := chiakiProbe(*hostOverride, "", 2500)
		b, _ := json.MarshalIndent(map[string]any{"found": ok, "result": res}, "", "  ")
		fmt.Println(string(b))
	case "serve":
		if err := serve(*dir, *port, *agentExe); err != nil {
			fmt.Fprintln(os.Stderr, "error:", err)
			os.Exit(1)
		}
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		os.Exit(2)
	}
}

func pairPS5(dir, host, accountIDB64, pinStr string) error {
	if host == "" {
		if res, ok := chiakiProbe("", "", 2500); ok && res.HostAddr != "" {
			host = res.HostAddr
		}
	}
	if host == "" {
		return fmt.Errorf("-host is required (could not auto-discover PS5 on LAN)")
	}
	acc, err := base64.StdEncoding.DecodeString(strings.TrimSpace(accountIDB64))
	if err != nil || len(acc) != 8 {
		return fmt.Errorf("-account-id must be a valid base64 PSN Account ID (8 bytes)")
	}
	pinClean := strings.ReplaceAll(strings.TrimSpace(pinStr), " ", "")
	pinVal, err := strconv.ParseUint(pinClean, 10, 32)
	if err != nil || len(pinClean) != 8 {
		return fmt.Errorf("-pin must be an 8-digit number from PS5 Settings -> System -> Remote Play -> Link Device")
	}
	regKey, morning, nick, mac, err := chiakiPair(host, acc, uint32(pinVal), true)
	if err != nil {
		return err
	}
	cfg := PS5Config{
		Host:      host,
		HostID:    strings.ReplaceAll(mac, ":", ""),
		MAC:       mac,
		Name:      nick,
		RegistKey: base64.StdEncoding.EncodeToString(regKey),
		RPKey:     base64.StdEncoding.EncodeToString(morning),
		PS5:       true,
	}
	if cfg.Name == "" {
		cfg.Name = "PlayStation 5"
	}
	if err := savePS5Config(dir, &cfg); err != nil {
		return err
	}
	fmt.Printf("Paired with %s (%s) and saved to %s\n", cfg.Name, cfg.Host, filepath.Join(dir, "ps5.json"))
	return nil
}

type activeSession struct {
	id     string
	pc     *webrtc.PeerConnection
	chiaki *ChiakiSession
	stopMu sync.Mutex
	closed bool
}

func (a *activeSession) close() {
	a.stopMu.Lock()
	if a.closed {
		a.stopMu.Unlock()
		return
	}
	a.closed = true
	a.stopMu.Unlock()

	if a.chiaki != nil {
		a.chiaki.Stop()
	}
	if a.pc != nil {
		_ = a.pc.Close()
	}
}

type bridgeServer struct {
	dir      string
	agentExe string

	mu     sync.Mutex
	active *activeSession

	probeMu   sync.Mutex
	lastProbe time.Time
	lastRes   ProbeResult
}

func (b *bridgeServer) loadCfg() (*PS5Config, error) {
	return loadPS5Config(b.dir)
}

func (b *bridgeServer) fetchICEServers() []webrtc.ICEServer {
	fallback := []webrtc.ICEServer{{URLs: []string{"stun:stun.cloudflare.com:3478"}}}
	if b.agentExe == "" {
		return fallback
	}
	out, err := exec.Command(b.agentExe, "turn", "-dir", b.dir).Output()
	if err != nil {
		log.Printf("turn fetch failed (%v); using STUN fallback", err)
		return fallback
	}
	var servers []webrtc.ICEServer
	if err := json.Unmarshal(out, &servers); err != nil || len(servers) == 0 {
		return fallback
	}
	return servers
}

func (b *bridgeServer) probeCached(cfg *PS5Config, maxAge time.Duration) ProbeResult {
	b.probeMu.Lock()
	defer b.probeMu.Unlock()
	if time.Since(b.lastProbe) < maxAge && b.lastRes.State != "" {
		return b.lastRes
	}
	res, ok := chiakiProbe(cfg.Host, cfg.HostID, 1500)
	if !ok && cfg.Host != "" {
		// Fallback to LAN broadcast in case the PS5's DHCP IP changed
		res, ok = chiakiProbe("", cfg.HostID, 1500)
		if ok && res.HostAddr != "" && res.HostAddr != cfg.Host {
			cfg.Host = res.HostAddr
			if res.HostID != "" {
				cfg.HostID = res.HostID
			}
			_ = savePS5Config(b.dir, cfg)
		}
	}
	if !ok {
		res = ProbeResult{State: "offline", HostAddr: cfg.Host, HostName: cfg.Name, IsPS5: cfg.PS5}
	}
	b.lastProbe = time.Now()
	b.lastRes = res
	return res
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (b *bridgeServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	cfg, err := b.loadCfg()
	if err != nil {
		writeJSON(w, 200, map[string]any{"configured": false, "state": "offline", "error": err.Error()})
		return
	}
	b.mu.Lock()
	streaming := b.active != nil && !b.active.closed
	b.mu.Unlock()
	if streaming {
		writeJSON(w, 200, map[string]any{
			"configured": true, "name": cfg.Name, "host": cfg.Host,
			"state": "streaming", "streaming": true, "target": "PS5",
		})
		return
	}
	res := b.probeCached(cfg, 4*time.Second)
	name := cfg.Name
	if res.HostName != "" {
		name = res.HostName
	}
	writeJSON(w, 200, map[string]any{
		"configured": true, "name": name, "host": res.HostAddr,
		"state": res.State, "streaming": false, "target": "PS5",
	})
}

func (b *bridgeServer) handleICE(w http.ResponseWriter, r *http.Request) {
	servers := b.fetchICEServers()
	writeJSON(w, 200, map[string]any{"iceServers": servers})
}

func (b *bridgeServer) handleWake(w http.ResponseWriter, r *http.Request) {
	cfg, err := b.loadCfg()
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	if cfg.Host == "" {
		res := b.probeCached(cfg, 0)
		if res.HostAddr == "" {
			writeJSON(w, 404, map[string]string{"error": "PS5 not found on LAN"})
			return
		}
		cfg.Host = res.HostAddr
	}
	if err := chiakiWakeup(cfg.Host, cfg.registKeyHex(), cfg.PS5); err != nil {
		writeJSON(w, 502, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// splitAnnexB splits an Annex-B H.264 byte stream into individual NAL units (without start codes).
func splitAnnexB(data []byte) [][]byte {
	var nals [][]byte
	i, n := 0, len(data)
	findStart := func(from int) (pos, scLen int) {
		for j := from; j+2 < n; j++ {
			if data[j] == 0 && data[j+1] == 0 {
				if data[j+2] == 1 {
					return j, 3
				}
				if j+3 < n && data[j+2] == 0 && data[j+3] == 1 {
					return j, 4
				}
			}
		}
		return -1, 0
	}
	pos, scLen := findStart(i)
	for pos >= 0 {
		start := pos + scLen
		next, nextLen := findStart(start)
		if next < 0 {
			if start < n {
				nals = append(nals, data[start:n])
			}
			break
		}
		if start < next {
			nals = append(nals, data[start:next])
		}
		pos, scLen = next, nextLen
	}
	return nals
}

func (b *bridgeServer) handleWebRTC(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		b.handleStop(w, r)
		return
	}
	cfg, err := b.loadCfg()
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	var req struct {
		SDP     string `json:"sdp"`
		Type    string `json:"type"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
		FPS     int    `json:"fps"`
		Bitrate int    `json:"bitrate"`
		Wake    bool   `json:"wake"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil || req.SDP == "" {
		writeJSON(w, 400, map[string]string{"error": "bad offer"})
		return
	}
	if req.Width <= 0 {
		req.Width = 1920
	}
	if req.Height <= 0 {
		req.Height = 1080
	}
	if req.FPS != 30 && req.FPS != 60 {
		req.FPS = 60
	}
	if req.Bitrate <= 0 {
		req.Bitrate = 15000
	}

	// Stop any existing session first
	b.mu.Lock()
	if b.active != nil {
		old := b.active
		b.active = nil
		b.mu.Unlock()
		old.close()
	} else {
		b.mu.Unlock()
	}

	// Discover / wake PS5 if in standby
	res := b.probeCached(cfg, 0)
	if res.HostAddr != "" {
		cfg.Host = res.HostAddr
	}
	if cfg.Host == "" {
		writeJSON(w, 503, map[string]string{"error": "PS5 wasn't found on the local network. Is it plugged in and on the same network as this PC?"})
		return
	}
	if res.State == "standby" && req.Wake {
		log.Printf("PS5 %s is in Rest Mode; sending wakeup packet", cfg.Host)
		_ = chiakiWakeup(cfg.Host, cfg.registKeyHex(), cfg.PS5)
		deadline := time.Now().Add(25 * time.Second)
		for i := 0; time.Now().Before(deadline); i++ {
			time.Sleep(1200 * time.Millisecond)
			if i == 1 {
				_ = chiakiWakeup(cfg.Host, cfg.registKeyHex(), cfg.PS5)
			}
			st, ok := chiakiProbe(cfg.Host, cfg.HostID, 1000)
			if ok && st.State == "ready" {
				log.Printf("PS5 %s woke up and is ready", cfg.Host)
				break
			}
		}
	}

	iceServers := b.fetchICEServers()
	pc, err := webrtc.NewPeerConnection(webrtc.Configuration{ICEServers: iceServers})
	if err != nil {
		writeJSON(w, 500, map[string]string{"error": "webrtc init: " + err.Error()})
		return
	}

	videoTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeH264},
		"video", "ps5-stream",
	)
	if err != nil {
		_ = pc.Close()
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	audioTrack, err := webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2},
		"audio", "ps5-stream",
	)
	if err != nil {
		_ = pc.Close()
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	videoSender, err := pc.AddTrack(videoTrack)
	if err != nil {
		_ = pc.Close()
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	audioSender, err := pc.AddTrack(audioTrack)
	if err != nil {
		_ = pc.Close()
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}

	sess := &activeSession{id: randHex(8), pc: pc}
	frameDur := time.Second / time.Duration(req.FPS)

	var (
		paramMu    sync.Mutex
		cachedSPS  []byte
		cachedPPS  []byte
		videoCount atomic.Uint64
		audioCount atomic.Uint64
	)
	startCode := []byte{0, 0, 0, 1}

	// Start Chiaki session
	cs, err := startChiakiSession(cfg, req.Width, req.Height, req.FPS, req.Bitrate, &ChiakiHandlers{
		OnVideo: func(sample []byte) {
			n := videoCount.Add(1)
			nals := splitAnnexB(sample)
			var hasSPS, hasPPS, hasIDR bool
			var types []byte
			for _, nal := range nals {
				if len(nal) == 0 {
					continue
				}
				nt := nal[0] & 0x1f
				types = append(types, nt)
				switch nt {
				case 7:
					hasSPS = true
					paramMu.Lock()
					cachedSPS = append([]byte(nil), nal...)
					paramMu.Unlock()
				case 8:
					hasPPS = true
					paramMu.Lock()
					cachedPPS = append([]byte(nil), nal...)
					paramMu.Unlock()
				case 5:
					hasIDR = true
				}
			}
			if n <= 5 {
				log.Printf("video frame #%d: %d bytes, nalTypes=%v", n, len(sample), types)
			}
			out := sample
			if hasIDR && (!hasSPS || !hasPPS) {
				paramMu.Lock()
				sps, pps := cachedSPS, cachedPPS
				paramMu.Unlock()
				if len(sps) > 0 && len(pps) > 0 {
					var buf bytes.Buffer
					buf.Grow(len(sps) + len(pps) + len(sample) + 8)
					buf.Write(startCode)
					buf.Write(sps)
					buf.Write(startCode)
					buf.Write(pps)
					buf.Write(sample)
					out = buf.Bytes()
				}
			}
			if err := videoTrack.WriteSample(media.Sample{Data: out, Duration: frameDur}); err != nil && n <= 5 {
				log.Printf("videoTrack.WriteSample err: %v", err)
			}
		},
		OnAudio: func(opus []byte) {
			n := audioCount.Add(1)
			if n == 1 {
				log.Printf("audio frame #1: %d bytes", len(opus))
			}
			_ = audioTrack.WriteSample(media.Sample{Data: opus, Duration: 10 * time.Millisecond})
		},
		OnEvent: func(evType, quitReason int, reasonStr string) {
			// CHIAKI_EVENT_CONNECTED = 0, CHIAKI_EVENT_QUIT = 9
			if evType == 9 {
				log.Printf("PS5 session quit (reason=%d: %s)", quitReason, reasonStr)
				go sess.close()
			} else if evType == 0 {
				log.Printf("PS5 Remote Play session connected")
				if sess.chiaki != nil {
					sess.chiaki.MarkConnected()
					if pc.ConnectionState() == webrtc.PeerConnectionStateConnected {
						sess.chiaki.RequestIDR()
					}
				}
			}
		},
	})
	if err != nil {
		_ = pc.Close()
		writeJSON(w, 502, map[string]string{"error": "PS5 connection failed: " + err.Error()})
		return
	}
	sess.chiaki = cs

	// Drain RTCP on both senders and forward browser PLI/FIR keyframe requests to PS5!
	go func() {
		for {
			pkts, _, err := videoSender.ReadRTCP()
			if err != nil {
				return
			}
			for _, p := range pkts {
				switch p.(type) {
				case *rtcp.PictureLossIndication, *rtcp.FullIntraRequest:
					cs.RequestIDR()
				}
			}
		}
	}()
	go func() {
		for {
			if _, _, err := audioSender.ReadRTCP(); err != nil {
				return
			}
		}
	}()

	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "input" {
			return
		}
		dc.OnMessage(func(msg webrtc.DataChannelMessage) {
			if !msg.IsString && len(msg.Data) >= 20 && msg.Data[0] == 1 {
				d := msg.Data
				buttons := binary.LittleEndian.Uint32(d[1:5])
				l2 := d[5]
				r2 := d[6]
				lx := int16(binary.LittleEndian.Uint16(d[7:9]))
				ly := int16(binary.LittleEndian.Uint16(d[9:11]))
				rx := int16(binary.LittleEndian.Uint16(d[11:13]))
				ry := int16(binary.LittleEndian.Uint16(d[13:15]))
				ta := d[15]
				tx := binary.LittleEndian.Uint16(d[16:18])
				ty := binary.LittleEndian.Uint16(d[18:20])
				cs.SetController(buttons, l2, r2, lx, ly, rx, ry, ta, tx, ty)
			}
		})
	})

	pc.OnConnectionStateChange(func(st webrtc.PeerConnectionState) {
		log.Printf("PS5 WebRTC state: %s", st.String())
		if st == webrtc.PeerConnectionStateConnected {
			// Request an immediate keyframe once WebRTC is up (and once more 600ms later) so browser renders instantly
			cs.RequestIDR()
			go func() {
				time.Sleep(600 * time.Millisecond)
				cs.RequestIDR()
			}()
		}
		if st == webrtc.PeerConnectionStateFailed || st == webrtc.PeerConnectionStateClosed || st == webrtc.PeerConnectionStateDisconnected {
			go func() {
				b.mu.Lock()
				if b.active == sess {
					b.active = nil
				}
				b.mu.Unlock()
				sess.close()
			}()
		}
	})

	if err := pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: req.SDP}); err != nil {
		sess.close()
		writeJSON(w, 400, map[string]string{"error": "bad SDP offer: " + err.Error()})
		return
	}
	answer, err := pc.CreateAnswer(nil)
	if err != nil {
		sess.close()
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	gatherDone := webrtc.GatheringCompletePromise(pc)
	if err := pc.SetLocalDescription(answer); err != nil {
		sess.close()
		writeJSON(w, 500, map[string]string{"error": err.Error()})
		return
	}
	select {
	case <-gatherDone:
	case <-time.After(3 * time.Second):
	}

	b.mu.Lock()
	b.active = sess
	b.mu.Unlock()

	ld := pc.LocalDescription()
	writeJSON(w, 200, map[string]any{
		"sessionId": sess.id,
		"type":      ld.Type.String(),
		"sdp":       ld.SDP,
	})
}

func (b *bridgeServer) handleStop(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	s := b.active
	b.active = nil
	b.mu.Unlock()
	if s != nil {
		s.close()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (b *bridgeServer) handleSleep(w http.ResponseWriter, r *http.Request) {
	// If a stream session is already active, tell the PS5 to enter Rest Mode over it.
	b.mu.Lock()
	s := b.active
	b.active = nil
	b.mu.Unlock()
	if s != nil && s.chiaki != nil {
		err := s.chiaki.GotoBed()
		time.Sleep(500 * time.Millisecond)
		s.close()
		b.probeMu.Lock()
		b.lastProbe = time.Time{}
		b.probeMu.Unlock()
		if err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		log.Printf("PS5 sent to Rest Mode (from active session)")
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}

	// Otherwise open a brief control session just to send the Rest Mode command.
	cfg, err := b.loadCfg()
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	res := b.probeCached(cfg, 0)
	if res.HostAddr != "" {
		cfg.Host = res.HostAddr
	}
	if res.State == "standby" {
		writeJSON(w, 200, map[string]any{"ok": true, "already": "standby"})
		return
	}
	if cfg.Host == "" || res.State == "offline" {
		writeJSON(w, 503, map[string]string{"error": "PS5 is offline"})
		return
	}

	connectedCh := make(chan struct{}, 1)
	quitCh := make(chan string, 1)
	cs, err := startChiakiSession(cfg, 1280, 720, 30, 5000, &ChiakiHandlers{
		OnEvent: func(evType, quitReason int, reasonStr string) {
			if evType == 0 {
				select {
				case connectedCh <- struct{}{}:
				default:
				}
			} else if evType == 9 {
				select {
				case quitCh <- reasonStr:
				default:
				}
			}
		},
	})
	if err != nil {
		writeJSON(w, 502, map[string]string{"error": "couldn't reach PS5: " + err.Error()})
		return
	}
	defer func() {
		cs.Stop()
		b.probeMu.Lock()
		b.lastProbe = time.Time{}
		b.probeMu.Unlock()
	}()

	select {
	case <-connectedCh:
		cs.MarkConnected()
		if err := cs.GotoBed(); err != nil {
			writeJSON(w, 502, map[string]string{"error": err.Error()})
			return
		}
		time.Sleep(600 * time.Millisecond)
		log.Printf("PS5 sent to Rest Mode")
		writeJSON(w, 200, map[string]any{"ok": true})
	case reason := <-quitCh:
		writeJSON(w, 502, map[string]string{"error": "PS5 closed connection: " + reason})
	case <-time.After(10 * time.Second):
		writeJSON(w, 504, map[string]string{"error": "timed out connecting to PS5"})
	}
}

func serve(dir string, port int, agentExe string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	lf, err := os.OpenFile(filepath.Join(dir, "ps5-bridge.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err == nil {
		if st, _ := lf.Stat(); st != nil && st.Size() > 5<<20 {
			_ = lf.Truncate(0)
		}
		log.SetOutput(io.MultiWriter(os.Stderr, lf))
	}

	srv := &bridgeServer{dir: dir, agentExe: agentExe}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/ps5/status", srv.handleStatus)
	mux.HandleFunc("/api/ps5/ice", srv.handleICE)
	mux.HandleFunc("/api/ps5/wake", srv.handleWake)
	mux.HandleFunc("/api/ps5/sleep", srv.handleSleep)
	mux.HandleFunc("/api/ps5/webrtc", srv.handleWebRTC)
	mux.HandleFunc("/api/ps5/stop", srv.handleStop)

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	log.Printf("beam-ps5-bridge %s listening on http://%s (dir=%s)", bridgeVersion, addr, dir)
	return http.ListenAndServe(addr, mux)
}
