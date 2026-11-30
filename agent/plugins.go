package main

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

var safeFileRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
var updateMu sync.Mutex
var localToken = func() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}()

type binaryEntry struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
}

type hubManifest struct {
	AgentVersion string                            `json:"agentVersion"`
	Agent        map[string]binaryEntry            `json:"agent"`
	Plugins      map[string]map[string]binaryEntry `json:"plugins"`
}

func platformKey() string {
	return runtime.GOOS + "-" + runtime.GOARCH
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fetchManifest(c *Config) (*hubManifest, error) {
	req, err := http.NewRequest("GET", c.BeamURL+"/agent/manifest", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	cl := &http.Client{Timeout: 20 * time.Second}
	r, err := cl.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, fmt.Errorf("manifest HTTP %d", r.StatusCode)
	}
	var m hubManifest
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		return nil, err
	}
	return &m, nil
}

// downloadVerified fetches /agent/files/<fileName>, verifies its SHA-256, and atomically replaces dstPath.
// On Windows, a running executable is moved to <dstPath>.old first before moving the new binary into place.
func downloadVerified(c *Config, fileName, expectedSHA, dstPath string) (bool, error) {
	if expectedSHA == "" {
		return false, errors.New("missing expected sha256")
	}
	if cur, err := fileSHA256(dstPath); err == nil && cur == expectedSHA {
		return false, nil // already up to date
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return false, err
	}
	req, err := http.NewRequest("GET", c.BeamURL+"/agent/files/"+fileName, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	cl := &http.Client{Timeout: 120 * time.Second}
	r, err := cl.Do(req)
	if err != nil {
		return false, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return false, fmt.Errorf("download %s HTTP %d", fileName, r.StatusCode)
	}
	tmp := dstPath + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		return false, err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(f, h), r.Body)
	closeErr := f.Close()
	if copyErr != nil {
		os.Remove(tmp)
		return false, copyErr
	}
	if closeErr != nil {
		os.Remove(tmp)
		return false, closeErr
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != expectedSHA {
		os.Remove(tmp)
		return false, fmt.Errorf("sha256 mismatch for %s: expected %s, got %s", fileName, expectedSHA, got)
	}
	old := dstPath + ".old"
	_ = os.Remove(old)
	if _, err := os.Stat(dstPath); err == nil {
		if err := os.Rename(dstPath, old); err != nil {
			os.Remove(tmp)
			return false, fmt.Errorf("rename old binary: %w", err)
		}
	}
	if err := os.Rename(tmp, dstPath); err != nil {
		_ = os.Rename(old, dstPath)
		os.Remove(tmp)
		return false, fmt.Errorf("install new binary: %w", err)
	}
	return true, nil
}

// checkSelfUpdate compares this binary's SHA-256 against beam-hub's manifest.
// Returns true if an update was installed.
func checkSelfUpdate(c *Config, ps *pluginSupervisor) bool {
	if !updateMu.TryLock() {
		return false
	}
	defer updateMu.Unlock()
	self, err := os.Executable()
	if err != nil {
		return false
	}
	_ = os.Remove(self + ".old") // clean up previous update leftover
	m, err := fetchManifest(c)
	if err != nil {
		return false
	}
	ent, ok := m.Agent[platformKey()]
	if !ok || !safeFileRe.MatchString(ent.File) || len(ent.SHA256) != 64 {
		return false
	}
	updated, err := downloadVerified(c, ent.File, ent.SHA256, self)
	if err != nil {
		log.Printf("self-update failed: %v", err)
		return false
	}
	if updated {
		log.Printf("updated beam-agent to %s (%s); restarting", m.AgentVersion, ent.SHA256[:12])
		return true
	}
	return false
}

func relaunchAndExit(ps *pluginSupervisor) {
	if ps != nil {
		ps.stopAll()
	}
	// On Windows, Scheduled Tasks don't restart on exit(0), so relaunch the updated binary explicitly.
	if runtime.GOOS == "windows" {
		if self, err := os.Executable(); err == nil {
			cmd := exec.Command(self, os.Args[1:]...)
			_ = cmd.Start()
		}
	}
	os.Exit(0)
}

// pluginSupervisor manages on-demand hash-pinned plugins (e.g. "engine", "ps5").
type pluginSupervisor struct {
	dir     string
	c       *Config
	mu      sync.Mutex
	running map[string]chan struct{}
}

func newPluginSupervisor(dir string, c *Config) *pluginSupervisor {
	return &pluginSupervisor{dir: dir, c: c, running: map[string]chan struct{}{}}
}

func (ps *pluginSupervisor) sync() {
	ps.mu.Lock()
	want := map[string]bool{}
	for _, p := range ps.c.Plugins {
		if p == "engine" || p == "ps5" {
			want[p] = true
		}
	}
	// Stop plugins no longer enabled
	for name, stop := range ps.running {
		if !want[name] {
			close(stop)
			delete(ps.running, name)
		}
	}
	// Start newly enabled plugins
	for name := range want {
		if _, ok := ps.running[name]; !ok {
			stop := make(chan struct{})
			ps.running[name] = stop
			go ps.runPlugin(name, stop)
		}
	}
	ps.mu.Unlock()
}

func (ps *pluginSupervisor) stopAll() {
	ps.mu.Lock()
	for name, stop := range ps.running {
		close(stop)
		delete(ps.running, name)
	}
	ps.mu.Unlock()
}

func (ps *pluginSupervisor) restartPlugin(name string) {
	ps.mu.Lock()
	if stop, ok := ps.running[name]; ok {
		close(stop)
		delete(ps.running, name)
	}
	ps.mu.Unlock()
	ps.sync()
}

func (ps *pluginSupervisor) setPlugin(name string, enable bool) error {
	if name != "engine" && name != "ps5" {
		return fmt.Errorf("unknown plugin %q", name)
	}
	ps.mu.Lock()
	has := false
	next := make([]string, 0, len(ps.c.Plugins)+1)
	for _, p := range ps.c.Plugins {
		if p == name {
			has = true
			if !enable {
				continue
			}
		}
		next = append(next, p)
	}
	if enable && !has {
		next = append(next, name)
	}
	ps.c.Plugins = next
	cb, _ := json.MarshalIndent(ps.c, "", "  ")
	err := os.WriteFile(filepath.Join(ps.dir, "agent.json"), cb, 0o600)
	ps.mu.Unlock()
	if err != nil {
		return err
	}
	ps.sync()
	return nil
}

func (ps *pluginSupervisor) runPlugin(name string, stop <-chan struct{}) {
	plugDir := filepath.Join(ps.dir, "plugins")
	self, _ := os.Executable()
	backoff := time.Second
	for {
		select {
		case <-stop:
			return
		default:
		}
		m, err := fetchManifest(ps.c)
		if err != nil {
			log.Printf("plugin %s manifest error: %v", name, err)
			select {
			case <-stop:
				return
			case <-time.After(15 * time.Second):
				continue
			}
		}
		platMap := m.Plugins[name]
		ent, ok := platMap[platformKey()]
		if !ok || !safeFileRe.MatchString(ent.File) || len(ent.SHA256) != 64 {
			log.Printf("plugin %s not available for %s", name, platformKey())
			select {
			case <-stop:
				return
			case <-time.After(60 * time.Second):
				continue
			}
		}
		dst := filepath.Join(plugDir, ent.File)
		if !strings.HasPrefix(filepath.Clean(dst), filepath.Clean(plugDir)+string(os.PathSeparator)) {
			log.Printf("plugin %s rejected unsafe filename %q", name, ent.File)
			return
		}
		if _, err := downloadVerified(ps.c, ent.File, ent.SHA256, dst); err != nil {
			log.Printf("plugin %s download failed: %v", name, err)
			select {
			case <-stop:
				return
			case <-time.After(30 * time.Second):
				continue
			}
		}
		var args []string
		switch name {
		case "engine":
			args = []string{"--bind", "127.0.0.1", "--port", "47810", "--agent", self, "--dir", ps.dir}
		case "ps5":
			args = []string{"serve", "-dir", ps.dir, "-port", fmt.Sprintf("%d", ps.c.PS5Port), "-agent", self}
		}
		env := append(os.Environ(), "BEAM_LOCAL_TOKEN="+localToken)
		start := time.Now()
		waitFn, killFn, err := startPluginProcess(name, dst, args, ps.dir, env)
		if err != nil {
			log.Printf("plugin %s start failed: %v", name, err)
		} else {
			done := make(chan error, 1)
			go func() { done <- waitFn() }()
			select {
			case <-stop:
				killFn()
				<-done
				return
			case err := <-done:
				log.Printf("plugin %s exited (%v); restarting", name, err)
			}
		}
		if time.Since(start) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-stop:
			return
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}
