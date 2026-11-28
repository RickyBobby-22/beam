package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestDownloadVerified(t *testing.T) {
	payload := []byte("hello-beam-plugin-binary-v1")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			http.Error(w, "unauth", 401)
			return
		}
		if r.URL.Path == "/agent/files/test.bin" {
			w.Write(payload)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dst := filepath.Join(dir, "plugins", "test.bin")
	c := &Config{BeamURL: srv.URL, Token: "tok123"}

	// Wrong SHA must fail and not create destination
	if _, err := downloadVerified(c, "test.bin", "0000", dst); err == nil {
		t.Fatal("expected sha mismatch error")
	}
	if _, err := os.Stat(dst); err == nil {
		t.Fatal("dst should not exist after mismatch")
	}

	// Valid SHA downloads and installs
	updated, err := downloadVerified(c, "test.bin", wantSHA, dst)
	if err != nil || !updated {
		t.Fatalf("expected updated=true, err=nil; got updated=%v err=%v", updated, err)
	}
	// Second call with same SHA is a no-op
	updated, err = downloadVerified(c, "test.bin", wantSHA, dst)
	if err != nil || updated {
		t.Fatalf("expected updated=false (already current), got updated=%v err=%v", updated, err)
	}
}
