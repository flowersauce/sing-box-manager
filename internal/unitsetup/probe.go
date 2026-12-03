//go:build linux

package unitsetup

import (
	"context"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
)

// Only the presence of authentication matters. Do not put inbound credentials in probe URLs.
type probeInbound struct {
	Type   string            `json:"type"`
	Listen string            `json:"listen"`
	Port   int               `json:"listen_port"`
	Users  []json.RawMessage `json:"users"`
	TLS    struct {
		Enabled bool `json:"enabled"`
	} `json:"tls"`
	NetNS         string `json:"netns"`
	BindInterface string `json:"bind_interface"`
	Detour        string `json:"detour"`
}

func (b probeInbound) proxyURL() string {
	if b.Port < 1 || b.Port > 65535 || len(b.Users) > 0 || b.TLS.Enabled || b.NetNS != "" || b.Detour != "" || b.BindInterface != "" && b.BindInterface != "lo" {
		return ""
	}
	var scheme string
	switch b.Type {
	case "mixed", "socks":
		scheme = "socks5h"
	case "http":
		scheme = "http"
	default:
		return ""
	}
	ip := net.ParseIP(b.Listen)
	switch {
	case ip == nil:
		return ""
	case ip.IsUnspecified() && ip.To4() != nil:
		ip = net.IPv4(127, 0, 0, 1)
	case ip.IsUnspecified():
		ip = net.IPv6loopback
	case !ip.IsLoopback():
		return ""
	}
	return scheme + "://" + net.JoinHostPort(ip.String(), strconv.Itoa(b.Port))
}

// ProbeCandidates reads the same merged profile that the core will load. An
// empty profile name refers to the currently installed active entry.
func (e Environment) ProbeCandidates(ctx context.Context, p Plan, name string) ([]string, error) {
	dir := p.Active
	if name != "" {
		if err := ValidateProfileName(name); err != nil {
			return nil, err
		}
		dir = e.profileDir(p, name)
		if p.Installed {
			items, err := e.Profiles(p)
			if err != nil {
				return nil, err
			}
			for _, item := range items {
				if item.Name == name {
					dir = item.dir
					break
				}
			}
		}
	}
	args := strings.Fields(p.Command)
	cfg, err := e.api.config(ctx, args[0], dir, args[2])
	if err != nil {
		return nil, err
	}
	var urls []string
	for _, b := range cfg.Inbounds {
		if u := b.proxyURL(); u != "" && !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	return urls, nil
}
