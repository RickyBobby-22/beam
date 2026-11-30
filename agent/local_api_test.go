package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsLocalTrayRequest(t *testing.T) {
	cases := []struct {
		name    string
		host    string
		headers map[string]string
		want    bool
	}{
		{
			name:    "valid tray request",
			host:    localAPIAddr,
			headers: map[string]string{"X-Beam-Tray": "1"},
			want:    true,
		},
		{
			name:    "missing tray header",
			host:    localAPIAddr,
			headers: map[string]string{},
			want:    false,
		},
		{
			name:    "dns rebinding host mismatch",
			host:    "evil.example:47809",
			headers: map[string]string{"X-Beam-Tray": "1"},
			want:    false,
		},
		{
			name:    "browser origin header",
			host:    localAPIAddr,
			headers: map[string]string{"X-Beam-Tray": "1", "Origin": "https://evil.example"},
			want:    false,
		},
		{
			name:    "browser referer header",
			host:    localAPIAddr,
			headers: map[string]string{"X-Beam-Tray": "1", "Referer": "https://evil.example/"},
			want:    false,
		},
		{
			name:    "browser sec-fetch-site header",
			host:    localAPIAddr,
			headers: map[string]string{"X-Beam-Tray": "1", "Sec-Fetch-Site": "same-origin"},
			want:    false,
		},
		{
			name:    "browser sec-fetch-mode header",
			host:    localAPIAddr,
			headers: map[string]string{"X-Beam-Tray": "1", "Sec-Fetch-Mode": "cors"},
			want:    false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "http://"+localAPIAddr+"/local/status", nil)
			req.Host = tc.host
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			if got := isLocalTrayRequest(req); got != tc.want {
				t.Fatalf("isLocalTrayRequest() = %v, want %v", got, tc.want)
			}
		})
	}
}
