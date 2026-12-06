//go:build nativeapi

package unitsetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Test only the installed core and loopback. Do not inherit a real API URL,
// credential, proxy, or home directory from the invoking shell.
type nativeCore struct {
	bin, dir, address, secret string
	cmd                       *exec.Cmd
	done                      chan error
	cacheEnabled              bool
}

func coreFixture(t *testing.T) *nativeCore {
	t.Helper()
	bin, err := exec.LookPath("sing-box")
	if err != nil {
		t.Fatal("requires sing-box >= 1.14 on PATH")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	var key [32]byte
	if _, err = rand.Read(key[:]); err != nil {
		t.Fatal(err)
	}
	c := &nativeCore{bin: bin, dir: t.TempDir(), address: addr, secret: hex.EncodeToString(key[:])}
	t.Cleanup(c.stop)
	return c
}
func (c *nativeCore) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, c.bin, args...)
	cmd.Dir = c.dir
	cmd.Env = []string{"HOME=" + c.dir, "XDG_CACHE_HOME=" + c.dir, "PATH=/usr/bin:/bin", "NO_COLOR=1"}
	return cmd
}

func (c *nativeCore) api(secret string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	cmd := c.command(ctx, append([]string{"api"}, args...)...)
	cmd.Env = append(cmd.Env, "BOX_API_URL=http://"+c.address, "BOX_API_SECRET="+secret)
	b, err := cmd.CombinedOutput()
	return strings.TrimSpace(strings.ReplaceAll(string(b), c.secret, "[redacted]")), err
}

func (c *nativeCore) config(secret string, groups bool) []byte {
	_, port, _ := net.SplitHostPort(c.address)
	n, _ := strconv.Atoi(port)
	cfg := map[string]any{"services": []any{map[string]any{"type": "api", "listen": "127.0.0.1", "listen_port": n, "secret": secret}}}
	if c.cacheEnabled {
		cfg["experimental"] = map[string]any{"cache_file": map[string]any{"enabled": true, "path": filepath.Join(c.dir, "cache.db")}}
	}
	if groups {
		cfg["outbounds"] = []any{
			map[string]any{"type": "selector", "tag": "fixture-group", "outbounds": []string{"first", "second"}},
			map[string]any{"type": "direct", "tag": "first"}, map[string]any{"type": "direct", "tag": "second"},
		}
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		panic(err)
	}
	return b
}

func (c *nativeCore) start(t *testing.T) {
	t.Helper()
	cfg := filepath.Join(c.dir, "config.json")
	cmd := c.command(context.Background(), "-D", c.dir, "-c", cfg, "run")
	var diag bytes.Buffer
	cmd.Stderr = &diag
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c.cmd = cmd
	c.done = make(chan error, 1)
	go func() { c.done <- cmd.Wait() }()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-c.done:
			c.cmd = nil
			t.Fatalf("isolated core exited: %v: %s", err, strings.ReplaceAll(diag.String(), c.secret, "[redacted]"))
		default:
		}
		if _, err := c.api(c.secret, "group", "list"); err == nil {
			return
		}
		time.Sleep(60 * time.Millisecond)
	}
	t.Fatal("isolated API never became ready")
}
func (c *nativeCore) stop() {
	if c.cmd == nil {
		return
	}
	c.cmd.Process.Signal(os.Interrupt)
	select {
	case <-c.done:
	case <-time.After(3 * time.Second):
		c.cmd.Process.Kill()
		<-c.done
	}
	c.cmd = nil
}

func TestCoreNativeAPI(t *testing.T) {
	for _, groups := range []bool{false, true} {
		t.Run(fmt.Sprintf("selector=%t", groups), func(t *testing.T) {
			c := coreFixture(t)
			c.cacheEnabled = groups
			if err := os.WriteFile(filepath.Join(c.dir, "config.json"), c.config(c.secret, groups), 0600); err != nil {
				t.Fatal(err)
			}
			c.start(t)
			for _, key := range []string{"", "wrong"} {
				out, err := c.api(key, "group", "list")
				if err == nil || !strings.Contains(strings.ToLower(out), "unauthenticated") {
					t.Fatalf("expected authentication failure, got %v %q", err, out)
				}
			}
			list, err := c.api(c.secret, "group", "list")
			if err != nil {
				t.Fatal(err, list)
			}
			t.Logf("group list: %q", list)
			if (!groups && list != "") || (groups && strings.Join(strings.Fields(list), " ") != "fixture-group selector first") {
				t.Fatalf("unexpected groups: %q", list)
			}
			if groups {
				if out, err := c.api(c.secret, "group", "select", "fixture-group", "second"); err != nil {
					t.Fatal(err, out)
				}
				out, err := c.api(c.secret, "group", "show", "fixture-group")
				if err != nil {
					t.Fatal(err, out)
				}
				if !strings.Contains(strings.Join(strings.Fields(out), " "), "Selected: second") {
					t.Fatalf("selection was not applied: %q", out)
				}
			}
			p := Plan{Active: c.dir, APIURL: "http://" + c.address, Command: c.bin + " -D " + c.dir + " run"}
			ctx := context.Background()
			client, err := System().ClientForPlan(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			if rows, err := client.Connections(ctx, true); err != nil || len(rows) != 0 {
				t.Fatalf("idle core: %v, %v", rows, err)
			}
			if traffic, err := client.Traffic(ctx); err != nil || traffic.Uplink == "" || traffic.Downlink == "" {
				t.Fatalf("native traffic: %v, %v", traffic, err)
			}
			got, err := client.List(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !groups {
				if got == nil || len(got) != 0 {
					t.Fatalf("expected an empty list, got %#v", got)
				}
				return
			}
			wantNodes := []Node{{Tag: "first", Type: "direct"}, {Tag: "second", Type: "direct"}}
			if len(got) != 1 || got[0].Tag != "fixture-group" || got[0].Type != "selector" || got[0].Selected != "second" || !slices.Equal(got[0].Nodes, wantNodes) {
				t.Fatalf("unexpected node list: %#v", got)
			}
			if _, err := client.Select(ctx, "fixture-group", "missing"); err == nil {
				t.Fatal("accepted missing node")
			}
			for _, previous := range []string{"second", "first"} {
				selection, err := client.Select(ctx, "fixture-group", "first")
				if err != nil || selection.Previous != previous || selection.Selected != "first" {
					t.Fatalf("selection=%+v err=%v", selection, err)
				}
			}

			if _, err := client.Select(ctx, "fixture-group", "second"); err != nil {
				t.Fatal(err)
			}
			c.stop()
			c.start(t)
			restored, err := client.List(ctx)
			if err != nil || len(restored) != 1 || restored[0].Selected != "second" {
				t.Fatalf("restart with cache enabled: groups=%v err=%v", restored, err)
			}

		})
	}
}

func TestCoreNativeAPIGroupLatency(t *testing.T) {
	var delay atomic.Int64
	delay.Store(40)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodHead {
			http.Error(w, "unsupported", http.StatusForbidden)
			return
		}
		latency := time.Duration(delay.Load()) * time.Millisecond
		if r.URL.Path == "/slow" {
			latency = 5500 * time.Millisecond
		}
		timer := time.NewTimer(latency)
		defer timer.Stop()
		select {
		case <-timer.C:
			w.WriteHeader(http.StatusNoContent)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	c := coreFixture(t)
	var cfg map[string]any
	if err := json.Unmarshal(c.config(c.secret, false), &cfg); err != nil {
		t.Fatal(err)
	}
	// Nested URLTest groups publish their readings independently.
	cfg["outbounds"] = []any{
		map[string]any{"type": "selector", "tag": "manual", "outbounds": []string{"auto", "slow"}},
		map[string]any{"type": "urltest", "tag": "auto", "outbounds": []string{"a", "b", "offline"}, "url": server.URL},
		map[string]any{"type": "urltest", "tag": "slow", "outbounds": []string{"c"}, "url": server.URL + "/slow"},
		map[string]any{"type": "direct", "tag": "a"}, map[string]any{"type": "direct", "tag": "b"},
		map[string]any{"type": "direct", "tag": "c"},
		map[string]any{"type": "http", "tag": "offline", "server": "127.0.0.1", "server_port": server.Listener.Addr().(*net.TCPAddr).Port},
	}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(c.dir, "config.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	c.start(t)
	ctx := context.Background()
	client := GroupsClient{c.bin, "http://" + c.address, c.secret}
	for _, tc := range []struct {
		group string
		ms    int64
		count int
		wait  time.Duration
	}{
		{"auto", 40, 3, 3 * time.Second}, {"manual", 150, 2, 8 * time.Second},
	} {
		delay.Store(tc.ms)
		observed := map[string]int{}
		report, err := client.WatchLatency(ctx, tc.group, tc.wait, func(changes []Node) {
			for _, n := range changes {
				observed[n.Tag] = n.DelayMS
			}
		})
		if err != nil || len(report.Nodes) != tc.count {
			t.Fatalf("report=%+v err=%v", report, err)
		}
		for _, node := range report.Nodes {
			if node.Tag == "offline" {
				if node.DelayMS != 0 {
					t.Fatalf("failed node reported a latency: %+v", node)
				}
				continue
			}
			minimum := int(tc.ms)
			if node.Tag == "slow" {
				minimum = 5500
			}
			if node.DelayMS < minimum {
				t.Fatalf("expected local URL delay >= %d ms, got %+v", minimum, node)
			}
		}
		if tc.group == "manual" && (!report.HistoryChanged || len(observed) == 0) {
			t.Fatal("missed update from selector test")
		}
	}
	report, err := client.TestLatency(ctx, "manual", 0)
	if err != nil || report.HistoryChanged || len(report.Nodes) != 2 || report.Nodes[0].DelayMS == 0 {
		t.Fatalf("immediate snapshot=%+v err=%v", report, err)
	}
	g, err := client.group(ctx, "manual")
	if err != nil || g.Selected != "auto" {
		t.Fatalf("selector=%+v err=%v", g, err)
	}
	if _, err := client.TestLatency(ctx, "missing", 0); err == nil {
		t.Fatal("accepted missing group")
	}
}

// Acceptance contract: a healthy data-plane probe cannot compensate for a
// broken, pre-existing control credential. The running service must survive.
func TestInitNativeAPIWrongCredential(t *testing.T) {
	c := coreFixture(t)
	if err := os.WriteFile(filepath.Join(c.dir, "config.json"), c.config(c.secret, true), 0600); err != nil {
		t.Fatal(err)
	}
	c.start(t)
	f := newFixture(t)
	f.api = systemAPI()
	file := filepath.Join(f.source, "part.json")
	old := c.config("wrong", true)
	if err := os.WriteFile(file, old, 0600); err != nil {
		t.Fatal(err)
	}
	r := Request{Unit: f.unit, Proxy: "http://127.0.0.1:7890", URL: "https://example.com/"}
	ctx := context.Background()
	p, err := f.Inspect(ctx, r)
	if err == nil {
		err = f.Apply(ctx, r, p.ID())
	}
	if err == nil {
		t.Error("init reported success with the wrong existing API credential")
	} else if !strings.Contains(strings.ToLower(err.Error()), "unauthenticated") && !strings.Contains(err.Error(), "认证") {
		t.Errorf("missing authentication diagnostic")
	}
	if f.restarts != 0 {
		t.Errorf("restarted a healthy service %d time(s)", f.restarts)
	}
	after, x := os.ReadFile(file)
	if x != nil || !bytes.Equal(old, after) {
		t.Error("existing API configuration changed")
	}
	for _, path := range []string{p.File, p.Active, filepath.Join(f.base(), "systemd.json")} {
		if path != "" {
			if _, x = os.Lstat(path); !errors.Is(x, os.ErrNotExist) {
				t.Errorf("unexpected setup artifact: %s", path)
			}
		}
	}
}

// Read the effective service configuration using the core's own merge rules.
// Only use input files from the temporary fake system tree and an isolated -D.
func effectiveAPI(t *testing.T, c *nativeCore, f *fixture) (address, secret string) {
	t.Helper()
	dir := filepath.Join(f.Root, "etc/systemd/system")
	b, err := os.ReadFile(filepath.Join(dir, f.unit+".d", "90-sbm.conf"))
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "ExecStart=") {
			args = strings.Fields(strings.TrimPrefix(line, "ExecStart="))
		}
	}
	dst := filepath.Join(c.dir, "effective.json")
	flags := []string{"-D", c.dir}
	for i := 0; i < len(args); i++ {
		if args[i] != "-C" && args[i] != "-c" {
			continue
		}
		if i+1 >= len(args) || !strings.HasPrefix(filepath.Clean(args[i+1]), f.Root+string(os.PathSeparator)) {
			t.Fatal("expected fixture configuration path")
		}
		flags = append(flags, args[i], args[i+1])
		i++
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := c.command(ctx, append(flags, "merge", dst)...).Run(); err != nil {
		t.Fatal("cannot merge staged configuration:", err)
	}
	b, err = os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Services []struct {
			Type, Listen, Secret string
			Port                 int `json:"listen_port"`
		}
	}
	if err = json.Unmarshal(b, &config); err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, s := range config.Services {
		if s.Type == "api" {
			found++
			address = net.JoinHostPort(s.Listen, strconv.Itoa(s.Port))
			secret = s.Secret
		}
	}
	if found != 1 {
		t.Fatalf("expected one native API service in the applied configuration, got %d", found)
	}
	return address, secret
}

func TestInitNativeAPIStopped(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(map[bool]string{true: "reuse", false: "provision"}[existing], func(t *testing.T) {
			f := newFixture(t)
			f.api = systemAPI()
			f.state = "inactive"
			c := coreFixture(t)
			src := filepath.Join(f.source, "part.json")
			old := []byte("{}")
			if existing {
				old = c.config(c.secret, false)
			}
			if err := os.WriteFile(src, old, 0600); err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()
			r := Request{Unit: f.unit}
			p, err := f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(preview, []byte(c.secret)) {
				t.Fatal("credential in preview")
			}
			if _, err = os.Lstat(f.base()); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("preview wrote system state")
			}
			if err = f.Apply(ctx, r, p.ID()); err != nil {
				t.Fatal(err)
			}
			if f.restarts != 0 || f.state != "inactive" {
				t.Fatal("started previously stopped core")
			}
			after, err := os.ReadFile(src)
			if err != nil || !bytes.Equal(old, after) {
				t.Fatal("changed original source")
			}
			addr, key := effectiveAPI(t, c, f)
			if existing && (addr != c.address || key != c.secret) {
				t.Fatal("existing endpoint or secret was replaced")
			}
			host, port, err := net.SplitHostPort(addr)
			if err != nil || !net.ParseIP(host).IsLoopback() || port == "0" || key == "" {
				t.Fatal("expected authenticated loopback API")
			}
			receipt, err := os.ReadFile(filepath.Join(f.base(), "systemd.json"))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(receipt, []byte(key)) {
				t.Fatal("credential in public receipt")
			}
			// Re-initialization must preserve the generated credential and endpoint.
			p, err = f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.Apply(ctx, r, p.ID()); err != nil {
				t.Fatal(err)
			}
			again, next := effectiveAPI(t, c, f)
			if again != addr || next != key {
				t.Fatal("re-initialization changed API credentials")
			}
		})
	}
}

func TestInitNativeAPIRollback(t *testing.T) {
	f := newFixture(t)
	f.api = systemAPI()
	c := coreFixture(t)
	cfg := c.config(c.secret, false)
	for _, path := range []string{filepath.Join(f.source, "part.json"), filepath.Join(c.dir, "config.json")} {
		if err := os.WriteFile(path, cfg, 0600); err != nil {
			t.Fatal(err)
		}
	}
	c.start(t)
	// Fail the control plane only after the applied restart. The simulated
	// proxy stays healthy, and restoring the original service restores the API.
	f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		out, err := f.run(ctx, name, args...)
		if err == nil && name == "systemctl" && len(args) > 3 && args[3] == "restart" {
			if f.restarts == 1 {
				c.stop()
			} else {
				c.start(t)
			}
		}
		return out, err
	}
	ctx := context.Background()
	r := Request{Unit: f.unit, Proxy: "http://127.0.0.1:7890", URL: "https://example.com/"}
	p, err := f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Apply(ctx, r, p.ID()); err == nil {
		t.Error("accepted healthy proxy despite unavailable API")
	}
	if f.restarts != 2 {
		t.Fatalf("wanted apply and rollback restarts, got %d", f.restarts)
	}
	if _, err = c.api(c.secret, "group", "list"); err != nil {
		t.Fatal("original API not restored")
	}
	for _, path := range []string{p.File, p.Active, f.journal(), filepath.Join(f.base(), "systemd.json")} {
		if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rollback left %s", path)
		}
	}
}

func TestInitNativeAPIProvisionRunning(t *testing.T) {
	f := newFixture(t)
	f.api = systemAPI()
	c := coreFixture(t)
	// The test core starts with exactly the merged configuration resolved from
	// the newly installed unit in the temporary system tree.
	f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		out, err := f.run(ctx, name, args...)
		if err == nil && name == "systemctl" && len(args) > 3 && args[3] == "restart" {
			if f.restarts == 1 {
				c.address, c.secret = effectiveAPI(t, c, f)
				b, err := os.ReadFile(filepath.Join(c.dir, "effective.json"))
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(c.dir, "config.json"), b, 0600); err != nil {
					t.Fatal(err)
				}
				c.start(t)
			} else {
				c.stop()
			}
		}
		return out, err
	}
	ctx := context.Background()
	r := Request{Unit: f.unit, Proxy: "http://127.0.0.1:7890", URL: "https://example.com/"}
	p, err := f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	groups := -1
	f.OnGroups = func(n int) { groups = n }
	if err = f.Apply(ctx, r, p.ID()); err != nil {
		t.Fatal(err)
	}
	if groups != 0 || f.restarts != 1 {
		t.Fatalf("groups=%d restarts=%d", groups, f.restarts)
	}
	if _, err = c.api("wrong", "group", "list"); err == nil {
		t.Fatal("generated service accepted an invalid secret")
	}
	info, err := os.Stat(p.APIFile)
	if err != nil || info.Mode().Perm() != 0640 {
		t.Fatal("unexpected credential file permissions")
	}
	if err = f.VerifyStarted(ctx, p.Unit); err != nil {
		t.Fatal(err)
	}
	r.Undo = true
	undo, err := f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Apply(ctx, r, undo.ID()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{p.APIFile, p.APIFile + ".undo"} {
		if _, err = os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("credential survived undo")
		}
	}
}

func TestCoreNativeAPIProfileSwitch(t *testing.T) {
	for _, existing := range []bool{false, true} {
		t.Run(fmt.Sprintf("existing-api-%t", existing), func(t *testing.T) { testProfileSwitch(t, existing) })
	}
}
func testProfileSwitch(t *testing.T, existing bool) {
	ctx := context.Background()
	f := newFixture(t)
	f.state = "inactive"
	f.api = systemAPI()
	c := coreFixture(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	second, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		l.Close()
		t.Fatal(err)
	}
	secondPort := second.Addr().(*net.TCPAddr).Port
	if err = second.Close(); err != nil {
		t.Fatal(err)
	}
	if err = l.Close(); err != nil {
		t.Fatal(err)
	}
	inbound := fmt.Sprintf(`{"inbounds":[{"type":"mixed","tag":"mixed","listen":"127.0.0.1","listen_port":%d}]}`, port)
	if err = os.WriteFile(filepath.Join(f.source, "part.json"), []byte(inbound), 0600); err != nil {
		t.Fatal(err)
	}
	if existing {
		if err = os.WriteFile(filepath.Join(f.source, "control.json"), c.config(c.secret, false), 0600); err != nil {
			t.Fatal(err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	defer server.Close()
	r := Request{Unit: f.unit, Proxy: fmt.Sprintf("http://127.0.0.1:%d", port), URL: server.URL}
	restart := func() {
		c.stop()
		c.address, c.secret = effectiveAPI(t, c, f)
		b, err := os.ReadFile(filepath.Join(c.dir, "effective.json"))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(c.dir, "config.json"), b, 0600); err != nil {
			t.Fatal(err)
		}
		c.start(t)
	}
	// Only systemd and its account boundary are simulated. Run check, curl
	// and all control-plane queries with the installed binaries.
	f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "runuser" {
			i := slices.Index(args, "--")
			coreArgs := slices.Clone(args[i+2:])
			coreArgs[1] = c.dir
			return "", c.command(ctx, coreArgs...).Run()
		}
		if name == "curl" {
			return "", exec.CommandContext(ctx, "curl", args...).Run()
		}
		out, err := f.run(ctx, name, args...)
		if err == nil && name == "systemctl" && args[3] == "restart" {
			restart()
		}
		return out, err
	}
	p, err := f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Apply(ctx, r, p.ID()); err != nil {
		t.Fatal(err)
	}
	f.state = "active"
	restart()
	p, err = f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if !existing {
		if err := f.ChangeProfile(ctx, ProfileChange{Action: "snapshot", Name: OriginalProfile, PlanID: p.ID(), Request: r}); err != nil {
			t.Fatal(err)
		}
		p, err = f.Inspect(ctx, r)
		if err != nil || !p.ProfilesReady {
			t.Fatal(p, err)
		}
		target, err := os.Readlink(p.Active)
		if err != nil || target == p.Source {
			t.Fatal(target, err)
		}
	}
	change := ProfileChange{Action: "import", Name: "second", Source: "/source.json", PlanID: p.ID(), Previous: OriginalProfile, Request: r,
		Config: []byte(fmt.Sprintf(`{"inbounds":[{"type":"http","listen":"127.0.0.1","listen_port":%d}],"outbounds":[{"type":"selector","tag":"test-group","outbounds":["direct","other"]},{"type":"direct","tag":"direct"},{"type":"direct","tag":"other"}]}`, secondPort))}
	if err = f.ChangeProfile(ctx, change); err != nil {
		t.Fatal(err)
	}
	idle := change
	idle.Action, idle.PreviousSource = "update", change.Source
	idle.ExpectedHash = ContentHash(change.Config)
	idle.Config = append(slices.Clone(change.Config), ' ')
	restarts := f.restarts
	if err := f.ChangeProfile(ctx, idle); err != nil {
		t.Fatal(err)
	}
	if f.restarts != restarts {
		t.Fatal("inactive profile refresh restarted active service")
	}
	change.Config = idle.Config
	invalid := change
	invalid.Name = "broken"
	invalid.Config = []byte(`{"outbounds":[{"type":"invalid"}]}`)
	if err = f.ChangeProfile(ctx, invalid); err == nil {
		t.Fatal("core accepted invalid outbound")
	}
	probe := func(profile string) string {
		t.Helper()
		urls, err := f.ProbeCandidates(ctx, p, profile)
		if err != nil || len(urls) != 1 {
			t.Fatalf("profile %q: candidates %v, err %v", profile, urls, err)
		}
		return urls[0]
	}
	use := func(oldURL, newURL string) {
		t.Helper()
		target, previous := probe(change.Name), probe("")
		if target != newURL || previous != oldURL {
			t.Fatalf("expected %s -> %s, got %s -> %s", oldURL, newURL, previous, target)
		}
		if err := f.ChangeProfile(ctx, change); err != nil {
			t.Fatal(err)
		}
	}
	originalURL := fmt.Sprintf("socks5h://127.0.0.1:%d", port)
	secondURL := fmt.Sprintf("http://127.0.0.1:%d", secondPort)
	change.Action = "select"
	use(originalURL, secondURL)
	if existing {
		if err := f.ChangeProfile(ctx, ProfileChange{Action: "snapshot", Name: OriginalProfile, PlanID: p.ID(), Request: r}); err != nil {
			t.Fatal(err)
		}
		p, err = f.Inspect(ctx, r)
		if err != nil || !p.ProfilesReady {
			t.Fatal(p, err)
		}
		change.PlanID = p.ID()
		link, err := os.Readlink(p.Active)
		if err != nil || link != f.profileDir(p, "second") {
			t.Fatal(link, err)
		}
	}
	restart()
	client, err := f.GroupsClient(ctx, f.unit)
	if err != nil {
		t.Fatal(err)
	}
	got, err := client.List(ctx)
	if err != nil || len(got) != 1 || got[0].Tag != "test-group" {
		t.Fatal(got, err)
	}
	// Exercise a real active refresh without relying on a persistent selector cache.
	if _, err := client.Select(ctx, "test-group", "other"); err != nil {
		t.Fatal(err)
	}
	update := change
	update.Action, update.Previous, update.PreviousSource = "update", change.Name, change.Source

	update.ExpectedHash = ContentHash(change.Config)
	update.Config = append(slices.Clone(change.Config), '\n')
	if err := f.ChangeProfile(ctx, update); err != nil {
		t.Fatal(err)
	}
	requireSelected := func() {
		t.Helper()
		g, err := client.group(ctx, "test-group")
		if err != nil || g.Selected != "other" {
			t.Fatal(g, err)
		}
	}
	requireSelected()
	stale := update
	if err := f.ChangeProfile(ctx, stale); err == nil {
		t.Fatal("accepted stale update")
	}
	// A failed service restart must roll back the refresh. The old
	// bytes and the manually selected node must both survive rollback.
	bad := update
	bad.ExpectedHash = ContentHash(update.Config)
	bad.Config = append(slices.Clone(update.Config), ' ')
	bad.Proxy = secondURL
	previousRun := f.Run
	failedChecks := 0
	f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "curl" {
			t.Fatal("unexpected connectivity probe")
		}
		if name == "systemctl" && slices.Contains(args, "restart") {
			current, _ := os.ReadFile(filepath.Join(p.Active, "config.json"))
			if bytes.Equal(current, bad.Config) {
				failedChecks++
				return "", errors.New("fixture rejected updated service restart")
			}
		}
		return previousRun(ctx, name, args...)
	}
	if err := f.ChangeProfile(ctx, bad); err == nil || failedChecks == 0 {
		t.Fatalf("rollback missing: checks=%d err=%v", failedChecks, err)
	}
	f.Run = previousRun
	current, err := os.ReadFile(filepath.Join(p.Active, "config.json"))
	if err != nil || !bytes.Equal(current, update.Config) {
		t.Fatal("old content was not restored", err)
	}
	requireSelected()
	// The provider removed the selected node. Use the core's new default.
	removed := update
	removed.ExpectedHash = ContentHash(update.Config)
	removed.Config = bytes.Replace(update.Config, []byte(`"outbounds":["direct","other"]`), []byte(`"outbounds":["direct"]`), 1)
	if err := f.ChangeProfile(ctx, removed); err != nil {
		t.Fatal(err)
	}
	g, err := client.group(ctx, "test-group")
	if err != nil || g.Selected != "direct" {
		t.Fatal(g, err)
	}
	change.Previous, change.Name = change.Name, OriginalProfile
	use(secondURL, originalURL)
	got, err = client.List(ctx)
	if err != nil || len(got) != 0 {
		t.Fatal("original configuration", got, err)
	}
}

// Simulate A -> B -> A on one native cache file. Both profiles define
// identical selector/member tags, so only the cache namespace distinguishes them.
func TestCoreNativeAPICacheScope(t *testing.T) {
	for _, separate := range []bool{false, true} {
		t.Run(fmt.Sprint("separate=", separate), func(t *testing.T) {
			c := coreFixture(t)
			c.cacheEnabled = true
			load := func(profile string) {
				t.Helper()
				c.stop()
				var cfg map[string]any
				if err := json.Unmarshal(c.config(c.secret, true), &cfg); err != nil {
					t.Fatal(err)
				}
				if separate {
					cfg["experimental"].(map[string]any)["cache_file"].(map[string]any)["cache_id"] = profile
				}
				data, err := json.Marshal(cfg)
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(filepath.Join(c.dir, "config.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
				c.start(t)
			}
			selected := func(want string) {
				t.Helper()
				list, err := c.api(c.secret, "group", "list")
				if err != nil || !strings.HasSuffix(list, "\t"+want) {
					t.Fatalf("want %s got %q err=%v", want, list, err)
				}
			}
			set := func(node string) {
				t.Helper()
				if _, err := c.api(c.secret, "group", "select", "fixture-group", node); err != nil {
					t.Fatal(err)
				}
			}
			load("a")
			set("second")
			load("b")
			if separate {
				selected("first")
			} else {
				selected("second")
			}
			set("first")
			load("a")
			if separate {
				selected("second")
			} else {
				selected("first")
			}
		})
	}
}
