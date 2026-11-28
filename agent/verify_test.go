package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func tok(k *rsa.PrivateKey, kid, email, aud string, exp time.Time) string {
	e := base64.RawURLEncoding
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": kid})
	p, _ := json.Marshal(map[string]any{
		"aud":   []string{aud},
		"iss":   "https://example-team.cloudflareaccess.com",
		"exp":   exp.Unix(),
		"email": email,
	})
	s := e.EncodeToString(h) + "." + e.EncodeToString(p)
	sum := sha256.Sum256([]byte(s))
	sig, _ := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	return s + "." + e.EncodeToString(sig)
}

func TestVerifier(t *testing.T) {
	realKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	wrongKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "test-kid-1"
	jwks := map[string]any{
		"keys": []map[string]string{{
			"kid": kid,
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(realKey.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(realKey.E)).Bytes()),
		}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(jwks)
	}))
	defer srv.Close()

	c := &Config{AccessTeam: "example-team", AccessAud: "53d7fae1", Owner: "owner@example.com"}
	v := newVerifier(c)
	v.certsURL = srv.URL

	// Valid token succeeds
	if err := v.check(tok(realKey, kid, "owner@example.com", "53d7fae1", time.Now().Add(time.Hour))); err != nil {
		t.Fatalf("valid token rejected: %v", err)
	}
	// Empty token rejected
	if err := v.check(""); err == nil {
		t.Fatal("empty token accepted")
	}
	// Unknown kid rejected
	if err := v.check(tok(realKey, "unknown-kid", "owner@example.com", "53d7fae1", time.Now().Add(time.Hour))); err == nil {
		t.Fatal("unknown kid accepted")
	}
	// Real kid, wrong signing key rejected
	if err := v.check(tok(wrongKey, kid, "owner@example.com", "53d7fae1", time.Now().Add(time.Hour))); err == nil || !strings.Contains(err.Error(), "signature") {
		t.Fatalf("bad signature accepted or wrong error: %v", err)
	}
	// Expired token rejected
	if err := v.check(tok(realKey, kid, "owner@example.com", "53d7fae1", time.Now().Add(-time.Hour))); err == nil {
		t.Fatal("expired token accepted")
	}
	// Wrong owner email rejected
	if err := v.check(tok(realKey, kid, "attacker@example.com", "53d7fae1", time.Now().Add(time.Hour))); err == nil {
		t.Fatal("wrong owner email accepted")
	}
}
