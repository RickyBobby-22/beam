//go:build windows

package main

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

// parseQtByteArrayRunes decodes Qt's Windows QSettings "@ByteArray(...)" format.
// Qt stores raw bytes directly as Latin-1 code points (0x0000..0x00FF) inside UTF-16
// (either as REG_SZ, or as REG_BINARY UTF-16LE when the byte array contains embedded NULs).
func parseQtByteArrayRunes(runes []rune) ([]byte, bool) {
	const prefix = "@ByteArray("
	if len(runes) < len(prefix)+1 {
		return nil, false
	}
	if string(runes[:len(prefix)]) != prefix || runes[len(runes)-1] != ')' {
		return nil, false
	}
	inner := runes[len(prefix) : len(runes)-1]
	out := make([]byte, len(inner))
	for i, r := range inner {
		out[i] = byte(r & 0xff)
	}
	return out, true
}

func readRegBytes(k registry.Key, name string) ([]byte, error) {
	if b, _, err := k.GetBinaryValue(name); err == nil {
		// Qt writes QByteArrays containing NUL bytes as REG_BINARY UTF-16LE "@ByteArray(...)".
		if len(b) >= 24 && len(b)%2 == 0 {
			u16 := make([]uint16, len(b)/2)
			for i := range u16 {
				u16[i] = binary.LittleEndian.Uint16(b[2*i : 2*i+2])
			}
			// Trim optional trailing UTF-16 NUL terminator if present after ')'
			for len(u16) > 0 && u16[len(u16)-1] == 0 {
				u16 = u16[:len(u16)-1]
			}
			if decoded, ok := parseQtByteArrayRunes(utf16.Decode(u16)); ok {
				return decoded, nil
			}
		}
		return b, nil
	}
	if s, _, err := k.GetStringValue(name); err == nil {
		if decoded, ok := parseQtByteArrayRunes([]rune(s)); ok {
			return decoded, nil
		}
		return []byte(s), nil
	}
	return nil, fmt.Errorf("missing registry value %s", name)
}

func importChiaki(dir, hostOverride string) error {
	base, err := registry.OpenKey(registry.CURRENT_USER, `Software\Chiaki\Chiaki\registered_hosts`, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		return fmt.Errorf("couldn't open chiaki-ng registry key: %w", err)
	}
	defer base.Close()
	subs, err := base.ReadSubKeyNames(-1)
	if err != nil || len(subs) == 0 {
		return errors.New("no registered consoles found in chiaki-ng")
	}

	var chosen *PS5Config
	for _, sub := range subs {
		k, err := registry.OpenKey(base, sub, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		target, _, _ := k.GetIntegerValue("target")
		nick, _, _ := k.GetStringValue("server_nickname")
		macBytes, _ := readRegBytes(k, "server_mac")
		regKey, err1 := readRegBytes(k, "rp_regist_key")
		rpKey, err2 := readRegBytes(k, "rp_key")
		k.Close()
		if err1 != nil || err2 != nil {
			continue
		}
		isPS5 := target >= 1000000
		cfg := &PS5Config{
			Name:      nick,
			Host:      hostOverride,
			MAC:       strings.ToUpper(hex.EncodeToString(macBytes)),
			RegistKey: base64.StdEncoding.EncodeToString(regKey),
			RPKey:     base64.StdEncoding.EncodeToString(rpKey),
			PS5:       isPS5,
		}
		if cfg.Name == "" {
			cfg.Name = "PlayStation 5"
		}
		chosen = cfg
		if isPS5 {
			break
		}
	}
	if chosen == nil {
		return errors.New("couldn't read registered console credentials from chiaki-ng")
	}

	// Probe LAN to discover the PS5's IP address automatically if not supplied.
	if chosen.Host == "" {
		res, ok := chiakiProbe("", chosen.MAC, 2500)
		if ok && res.HostAddr != "" {
			chosen.Host = res.HostAddr
			chosen.HostID = res.HostID
			if res.HostName != "" {
				chosen.Name = res.HostName
			}
		}
	}

	if err := savePS5Config(dir, chosen); err != nil {
		return err
	}
	fmt.Printf("imported %s (host=%s, mac=%s, ps5=%v) -> %s\n", chosen.Name, chosen.Host, chosen.MAC, chosen.PS5, dir)
	return nil
}
