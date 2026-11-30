package main

import (
	"encoding/json"
	"log"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

var (
	agentConnected   atomic.Bool
	agentConnSince   atomic.Int64
	activeConnMu     sync.Mutex
	activeConnCloser func()
)

func setActiveSession(connected bool, closer func()) {
	agentConnected.Store(connected)
	if connected {
		agentConnSince.Store(time.Now().Unix())
	}
	activeConnMu.Lock()
	activeConnCloser = closer
	activeConnMu.Unlock()
}

const localAPIAddr = "127.0.0.1:47809"

func isLocalTrayRequest(r *http.Request) bool {
	if r.Host != localAPIAddr {
		return false
	}
	if r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" {
		return false
	}
	if r.Header.Get("Sec-Fetch-Site") != "" || r.Header.Get("Sec-Fetch-Mode") != "" {
		return false
	}
	return r.Header.Get("X-Beam-Tray") == "1"
}

func startLocalAPI(dir string, c *Config, ps *pluginSupervisor) {
	mux := http.NewServeMux()
	engineClient := &http.Client{Timeout: 600 * time.Millisecond}

	mux.HandleFunc("/local/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isLocalTrayRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		ps.mu.Lock()
		engEnabled := false
		for _, p := range ps.c.Plugins {
			if p == "engine" {
				engEnabled = true
				break
			}
		}
		ps.mu.Unlock()

		var engStats json.RawMessage
		if engEnabled {
			req, _ := http.NewRequest("GET", "http://127.0.0.1:47810/api/stats", nil)
			if localToken != "" {
				req.Header.Set("Authorization", "Bearer "+localToken)
			}
			if resp, err := engineClient.Do(req); err == nil {
				if resp.StatusCode == 200 {
					var raw json.RawMessage
					if json.NewDecoder(resp.Body).Decode(&raw) == nil {
						engStats = raw
					}
				}
				resp.Body.Close()
			}
		}

		out := map[string]any{
			"version":        version,
			"name":           hostname(),
			"owner":          c.Owner,
			"beamUrl":        c.BeamURL,
			"connected":      agentConnected.Load(),
			"connectedSince": agentConnSince.Load(),
			"engineEnabled":  engEnabled,
			"logPath":        filepath.Join(dir, "agent.log"),
		}
		if len(engStats) > 0 {
			out["engine"] = engStats
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(out)
	})

	mux.HandleFunc("/local/action", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !isLocalTrayRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var body struct {
			Action string `json:"action"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch body.Action {
		case "enable-engine":
			if err := ps.setPlugin("engine", true); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "disable-engine":
			if err := ps.setPlugin("engine", false); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "restart-engine":
			ps.restartPlugin("engine")
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "reconnect":
			activeConnMu.Lock()
			cl := activeConnCloser
			activeConnMu.Unlock()
			if cl != nil {
				cl()
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
		case "check-update":
			updated := checkSelfUpdate(c, ps)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "updated": updated})
			if updated {
				go func() {
					time.Sleep(300 * time.Millisecond)
					relaunchAndExit(ps)
				}()
			}
		default:
			http.Error(w, "unknown action", http.StatusBadRequest)
		}
	})

	srv := &http.Server{
		Addr:              localAPIAddr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Printf("local tray API stopped: %v", err)
		}
	}()
}
