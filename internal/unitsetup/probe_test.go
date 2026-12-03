//go:build linux

package unitsetup

import (
	"encoding/json"
	"testing"
)

func TestProxyProbeInbound(t *testing.T) {
	tests := []struct{ config, want string }{
		{`{"type":"mixed","listen":"127.0.0.1","listen_port":7890}`, "socks5h://127.0.0.1:7890"},
		{`{"type":"http","listen":"::","listen_port":8080}`, "http://[::1]:8080"},
		{`{"type":"socks","listen":"0.0.0.0","listen_port":1080,"users":[]}`, "socks5h://127.0.0.1:1080"},
		{`{"type":"http","listen":"::1","listen_port":0}`, ""},
		{`{"type":"http","listen":"192.0.2.1","listen_port":8080}`, ""},
		{`{"type":"http","listen":"::1","listen_port":8080,"tls":{"enabled":true}}`, ""},
		{`{"type":"socks","listen":"::1","listen_port":1080,"users":[{"username":"example"}]}`, ""},
		{`{"type":"mixed","listen":"::1","listen_port":7890,"netns":"custom"}`, ""},
		{`{"type":"tun"}`, ""},
		{`{"type":"shadowsocks","listen":"::1","listen_port":1080}`, ""},
	}
	for _, tt := range tests {
		var b probeInbound
		if err := json.Unmarshal([]byte(tt.config), &b); err != nil {
			t.Fatal(err)
		}
		if got := b.proxyURL(); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.config, got, tt.want)
		}
	}
}
