package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type PS5Config struct {
	Name      string `json:"name"`
	Host      string `json:"host"`
	HostID    string `json:"hostId,omitempty"`
	MAC       string `json:"mac,omitempty"`
	RegistKey string `json:"registKey"` // base64 of 16-byte rp_regist_key
	RPKey     string `json:"rpKey"`     // base64 of 16-byte rp_key (morning)
	PS5       bool   `json:"ps5"`
}

func (c *PS5Config) registKeyBytes() ([]byte, error) {
	return base64.StdEncoding.DecodeString(c.RegistKey)
}

func (c *PS5Config) rpKeyBytes() ([]byte, error) {
	return base64.StdEncoding.DecodeString(c.RPKey)
}

func (c *PS5Config) registKeyHex() string {
	b, err := c.registKeyBytes()
	if err != nil {
		return ""
	}
	// regist_key is a null-padded ASCII hex string (e.g. "1234abcd\0\0...")
	n := len(b)
	for i, ch := range b {
		if ch == 0 {
			n = i
			break
		}
	}
	return string(b[:n])
}

func loadPS5Config(dir string) (*PS5Config, error) {
	p := filepath.Join(dir, "ps5.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("no ps5.json in %s (run import-chiaki first)", dir)
	}
	var c PS5Config
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

func savePS5Config(dir string, c *PS5Config) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	return os.WriteFile(filepath.Join(dir, "ps5.json"), b, 0o600)
}
