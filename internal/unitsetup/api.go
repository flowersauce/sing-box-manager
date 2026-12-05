//go:build linux

package unitsetup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

// Never serialize a credential into a plan, journal or status.
type apiService struct {
	raw    json.RawMessage
	Type   string `json:"type"`
	Listen string `json:"listen"`
	Port   int    `json:"listen_port"`
	Secret string `json:"secret,omitempty"`
	TLS    struct {
		Enabled bool `json:"enabled"`
	} `json:"tls,omitempty"`
}

// Keep unmodeled native API options when copying an existing service definition.
func (s *apiService) UnmarshalJSON(data []byte) error {
	type fields apiService
	if err := json.Unmarshal(data, (*fields)(s)); err != nil {
		return err
	}
	if s.Type == "api" {
		s.raw = append(json.RawMessage(nil), data...)
	}
	return nil
}

type controlConfig struct {
	Services []apiService   `json:"services"`
	Inbounds []probeInbound `json:"inbounds,omitempty"`
}
type apiBackend struct {
	config func(context.Context, string, string, string) (controlConfig, error)
	port   func(int) bool
	probe  func(context.Context, string, string, string) (int, error)
}

func systemAPI() apiBackend { return apiBackend{readControlConfig, portAvailable, probeGroups} }

func readControlConfig(ctx context.Context, binary, dir, work string) (controlConfig, error) {
	// The merged document can contain all of the user's credentials.
	b, err := mergeConfig(ctx, binary, dir, work)
	var cfg controlConfig
	if err == nil {
		err = json.Unmarshal(b, &cfg)
	}
	return cfg, err
}

func mergeConfig(ctx context.Context, binary, dir, work string) ([]byte, error) {
	temp, err := os.MkdirTemp("", "sbm-config-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	file := filepath.Join(temp, "merged.json")
	// Resolve the client independently of PATH when running under sudo.
	cmd := exec.CommandContext(ctx, clientBinary(binary), "-D", work, "-C", dir, "merge", file)
	// A new service's StateDirectory is created by systemd on first start.
	if _, err = os.Stat(work); errors.Is(err, os.ErrNotExist) {
		cmd.Args[2] = temp
	}
	if err = cmd.Run(); err != nil {
		return nil, fmt.Errorf(i18n.T("api.merge.failed"), err)
	}
	return os.ReadFile(file)
}
func portAvailable(port int) bool {
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return false
	}
	l.Close()
	return true
}
func (cfg controlConfig) existing() (address, key string, err error) {
	for _, s := range cfg.Services {
		if s.Type != "api" {
			continue
		}
		if address != "" {
			return "", "", errors.New(i18n.T("api.multiple"))
		}
		ip := net.ParseIP(s.Listen)
		if ip == nil || ip.IsUnspecified() {
			if s.Listen == "" || s.Listen == "0.0.0.0" {
				ip = net.IPv4(127, 0, 0, 1)
			} else if s.Listen == "::" {
				ip = net.IPv6loopback
			} else {
				return "", "", errors.New(i18n.T("api.address.unknown"))
			}
		}
		if !ip.IsLoopback() {
			addrs, x := net.InterfaceAddrs()
			if x != nil {
				return "", "", x
			}
			local := false
			for _, a := range addrs {
				if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
					local = true
					break
				}
			}
			if !local {
				return "", "", errors.New(i18n.T("api.address.external"))
			}
		}
		if s.Port < 1 || s.Port > 65535 {
			return "", "", errors.New(i18n.T("api.port.invalid"))
		}
		scheme := "http"
		if s.TLS.Enabled {
			scheme = "https"
		}
		address = scheme + "://" + net.JoinHostPort(ip.String(), strconv.Itoa(s.Port))
		key = s.Secret
	}
	return
}
func probeGroups(ctx context.Context, binary, endpoint, secret string) (int, error) {
	out, err := groupQuery(ctx, binary, endpoint, secret, "list")
	if len(out) == 0 || err != nil {
		return 0, err
	}
	return 1 + strings.Count(out, "\n"), nil
}
func groupQuery(ctx context.Context, binary, endpoint, secret string, args ...string) (string, error) {
	return apiQuery(ctx, binary, endpoint, secret, append([]string{"group"}, args...)...)
}

func apiQuery(ctx context.Context, binary, endpoint, secret string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3500*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, clientBinary(binary), append([]string{"api"}, args...)...)
	cmd.Env = append(os.Environ(), "BOX_API_URL="+endpoint, "BOX_API_SECRET="+secret, "NO_PROXY=*", "no_proxy=*")
	out, err := cmd.Output()
	if err == nil {
		return strings.TrimRight(string(out), "\r\n"), nil
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && strings.Contains(strings.ToLower(string(exit.Stderr)), "unauthenticated") {
		return "", errors.New(i18n.T("api.auth.failed"))
	}
	return "", fmt.Errorf(i18n.T("api.connect.failed"), endpoint, err)
}
func (e Environment) planAPI(ctx context.Context, p *Plan) error {
	dir := p.Source
	if p.Installed {
		dir = p.Active
	}
	cfg, err := e.api.config(ctx, strings.Fields(p.Command)[0], dir, strings.Fields(p.Command)[2])
	if err != nil {
		return err
	}
	endpoint, _, err := cfg.existing()
	if err != nil {
		return err
	}
	if p.Installed && p.APIURL == "" {
		return errors.New(i18n.T("api.receipt.missing"))
	}
	if p.Installed && p.APIFile != "" {
		info, err := os.Lstat(p.APIFile)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0027 != 0 {
			return errors.New(i18n.T("api.fragment.permissions"))
		}
		if endpoint != "" {
			return errors.New(i18n.T("api.duplicate"))
		}
		return nil
	}
	if endpoint != "" {
		if p.Installed && endpoint != p.APIURL {
			return errors.New(i18n.T("api.address.changed"))
		}
		p.APIURL = endpoint
		return nil
	}
	if p.Installed {
		return errors.New(i18n.T("api.unit.missing"))
	}
	path := filepath.Join(e.base(), "control.json")
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf(i18n.T("api.fragment.exists"), path)
	}
	for port := 9090; port < 9190; port++ {
		reserved := false
		for _, in := range cfg.Inbounds {
			if in.Port == port {
				reserved = true
				break
			}
		}
		for _, svc := range cfg.Services {
			if svc.Port == port {
				reserved = true
				break
			}
		}
		if reserved || !e.api.port(port) {
			continue
		}
		p.APIURL = fmt.Sprintf("http://127.0.0.1:%d", port)
		p.APIFile = path
		p.Command = strings.TrimSuffix(p.Command, " run") + " -c " + path + " run"
		return nil
	}
	return errors.New(i18n.T("api.port.unavailable"))
}
func (e Environment) checkAPI(ctx context.Context, p Plan, managed bool) error {
	if p.APIFile != "" && !managed {
		return nil
	}
	endpoint, key, err := e.credentials(ctx, p, managed)
	if err != nil || endpoint == "" {
		return err
	}
	count, err := e.api.probe(ctx, strings.Fields(p.Command)[0], endpoint, key)
	if err == nil && managed && e.OnGroups != nil {
		e.OnGroups(count)
	}
	return err
}

// Publish a complete fragment without overwriting an existing file.
func createControlFile(ctx context.Context, p Plan, gid int) error {
	u, err := url.Parse(p.APIURL)
	if err != nil {
		return err
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return err
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		return err
	}
	cfg := controlConfig{Services: []apiService{{Type: "api", Listen: "127.0.0.1", Port: port, Secret: hex.EncodeToString(key[:])}}}
	f, err := os.CreateTemp(filepath.Dir(p.APIFile), ".control-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(cfg); err == nil && gid != os.Getegid() {
		err = f.Chown(-1, gid)
	}
	if err == nil {
		err = f.Chmod(0640)
	}
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		return err
	}
	if err = grantCallerRead(ctx, f.Name()); err != nil {
		return err
	}
	return os.Link(f.Name(), p.APIFile)
}
func grantCallerRead(ctx context.Context, path string) error {
	if uid := os.Getenv("SUDO_UID"); os.Geteuid() == 0 && uid != "" && uid != "0" {
		n, x := strconv.ParseUint(uid, 10, 32)
		if x != nil {
			return errors.New(i18n.T("auth.uid.invalid"))
		}
		if x = exec.CommandContext(ctx, "/usr/bin/setfacl", "-m", fmt.Sprintf("u:%d:r--", n), path).Run(); x != nil {
			return fmt.Errorf(i18n.T("auth.acl.failed"), x)
		}
	}
	return nil
}

// VerifyStarted checks the control plane after systemd reports a managed unit
// active. A service with no management receipt is outside this contract.
func (e Environment) VerifyStarted(ctx context.Context, unit string) error {
	p, err := e.receipt()
	if errors.Is(err, os.ErrNotExist) || err == nil && p.Unit != unit {
		return nil
	}
	if err != nil {
		return err
	}
	if p.APIURL == "" {
		return errors.New(i18n.T("api.receipt.reinit"))
	}
	for attempt := 0; attempt < 6; attempt++ {
		err = e.checkAPI(ctx, p, true)
		if err == nil {
			return nil
		}
		if attempt < 5 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	return fmt.Errorf(i18n.T("api.start.verify"), err)
}

// PreviewAPI authenticates to an existing running endpoint before the user
// confirms any system changes. Stopped and newly provisioned APIs are checked later.
func (e Environment) PreviewAPI(ctx context.Context, p Plan) (bool, error) {
	if !p.Running || p.Undo || p.Recovery || (!p.Installed && (p.Create || p.APIFile != "")) {
		return false, nil
	}
	err := e.checkAPI(ctx, p, p.Installed)
	return err == nil, err
}

func (e Environment) credentials(ctx context.Context, p Plan, managed bool) (string, string, error) {
	var cfg controlConfig
	var err error
	if p.APIFile != "" {
		var b []byte
		b, err = os.ReadFile(p.APIFile)
		if err == nil {
			err = json.Unmarshal(b, &cfg)
		}
	} else {
		dir := p.Source
		if managed {
			dir = p.Active
		}
		cfg, err = e.api.config(ctx, strings.Fields(p.Command)[0], dir, strings.Fields(p.Command)[2])
	}
	if err != nil {
		return "", "", err
	}
	endpoint, key, err := cfg.existing()
	if err != nil {
		return "", "", err
	}
	if p.APIURL == "" {
		return "", "", nil
	} // undo/recover a legacy receipt
	if endpoint == "" || endpoint != p.APIURL {
		return "", "", errors.New(i18n.T("api.address.drift"))
	}
	return endpoint, key, nil
}
