package main

import (
	"encoding/base64"
	"testing"
)

func TestRegistKeyHex(t *testing.T) {
	raw := append([]byte("1a2b3c4d"), make([]byte, 8)...)
	c := &PS5Config{RegistKey: base64.StdEncoding.EncodeToString(raw)}
	if got := c.registKeyHex(); got != "1a2b3c4d" {
		t.Fatalf("got %q, want 1a2b3c4d", got)
	}
}
