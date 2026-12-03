package unitsetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

func TestMain(m *testing.M) { _ = i18n.Set("zh-CN"); os.Exit(m.Run()) }

type fixture struct {
	Environment
	original, source, unit, state string
	restarts                      int
	failNext, enabled             bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{unit: "fixture.service", state: "active"}
	f.Root = t.TempDir()
	f.Run = f.run
	f.api = apiBackend{config: func(context.Context, string, string, string) (controlConfig, error) { return controlConfig{}, nil }, port: func(int) bool { return true }, probe: func(context.Context, string, string, string) (int, error) { return 0, nil }}
	f.source = filepath.Join(f.Root, "input")
	f.original = filepath.Join(f.Root, "vendor.service")
	if err := os.Mkdir(f.source, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.source, "part.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.original, []byte(strings.ReplaceAll(template, "/etc/sing-box", f.source)), 0644); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *fixture) run(_ context.Context, name string, args ...string) (string, error) {
	if name == "id" {
		return fmt.Sprint(os.Getegid()), nil
	}
	if name == "systemd-run" || name == "runuser" || name == "curl" {
		return "", nil
	}
	if name != "systemctl" {
		return "", fmt.Errorf("unexpected %s", name)
	}
	args = args[3:]
	dir := filepath.Join(f.Root, "etc/systemd/system")
	fragment := f.original
	if fragment == "" {
		fragment = filepath.Join(dir, f.unit)
	}
	data, err := os.ReadFile(fragment)
	missing := errors.Is(err, os.ErrNotExist)
	var drops, cmd string
	path := filepath.Join(dir, f.unit+".d", "90-sbm.conf")
	if b, x := os.ReadFile(path); x == nil {
		drops = path
		data = b
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "ExecStart=") {
			cmd = strings.TrimPrefix(line, "ExecStart=")
		}
	}
	cmd = "{ argv[]=" + cmd + " ; }"
	switch args[0] {
	case "show":
		if args[1] == "-p" {
			if args[2] == "Group" {
				return "", nil
			}
			if args[2] == "User" {
				return "sing-box", nil
			}
			return cmd, nil
		}
		if missing {
			return "LoadState=not-found", errors.New("missing")
		}
		return fmt.Sprintf("Id=%s\nFragmentPath=%s\nDropInPaths=%s\nLoadState=loaded\nSubState=running\nActiveState=%s\nExecStart=%s", f.unit, fragment, drops, f.state, cmd), nil
	case "restart":
		f.restarts++
		if f.failNext {
			f.failNext = false
			return "", errors.New("failed start")
		}
		f.state = "active"
	case "disable":
		f.enabled = false
	case "enable":
		f.enabled = true
	case "stop":
		f.state = "inactive"
	case "is-enabled":
		if f.enabled {
			return "enabled", nil
		}
		return "disabled", errors.New("disabled")
	case "daemon-reload", "is-active":
	default:
		return "", fmt.Errorf("unexpected %v", args)
	}
	return "", nil
}
func TestLifecycle(t *testing.T) {
	for _, scenario := range []string{"running", "stopped", "rollback", "create", "missing", "drift"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			r := Request{Unit: f.unit, Proxy: "http://127.0.0.1:7890", URL: "https://example.com/"}
			if scenario == "stopped" {
				f.state = "inactive"
			}
			if scenario == "create" || scenario == "missing" {
				f.original = ""
				f.state = "inactive"
			}
			if scenario == "create" {
				r.Create = true
				r.ConfigDir = f.source
				r.Binary = "/usr/bin/sing-box"
				r.Start = true
				r.Enable = true
			}
			ctx := context.Background()
			p, err := f.Inspect(ctx, r)
			if scenario == "missing" {
				if err == nil {
					t.Fatal("implicit create")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			f.failNext = scenario == "rollback"
			err = f.Apply(ctx, r, p.ID())
			if scenario == "rollback" {
				if err == nil || f.restarts != 2 {
					t.Fatalf("rollback %v restarts %d", err, f.restarts)
				}
				for _, path := range []string{p.File, p.Active} {
					if _, x := os.Lstat(path); !errors.Is(x, os.ErrNotExist) {
						t.Fatal(path, x)
					}
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if scenario == "create" && !f.enabled {
				t.Fatal("enable missing")
			}
			if scenario == "drift" {
				if err = os.WriteFile(f.original, []byte(strings.ReplaceAll(template, "/etc/sing-box", f.source)+"\n"), 0644); err != nil {
					t.Fatal(err)
				}
				if _, err = f.Inspect(ctx, r); err == nil {
					t.Fatal("upstream drift ignored")
				}
			}
			if scenario != "drift" {
				p, err = f.Inspect(ctx, r)
				if err != nil {
					t.Fatal(err)
				}
				n := f.restarts
				if err = f.Apply(ctx, r, p.ID()); err != nil || n != f.restarts {
					t.Fatal("retry restarted", err)
				}
			}
			r = Request{Unit: f.unit, Undo: true, Proxy: r.Proxy, URL: r.URL}
			p, err = f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.Apply(ctx, r, p.ID()); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Lstat(p.File); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("left managed file", err)
			}
			if scenario == "stopped" && f.restarts != 0 {
				t.Fatal("started stopped service")
			}
			if scenario == "create" && (f.enabled || f.state != "inactive") {
				t.Fatal("created service remained active")
			}
		})
	}
}

func TestVerifyInstalled(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	r := Request{Unit: f.unit, Proxy: "http://127.0.0.1:7890", URL: "https://example.com/"}
	p, err := f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Apply(ctx, r, p.ID()); err != nil {
		t.Fatal(err)
	}
	curl, api := 0, 0
	f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		switch {
		case name == "curl":
			curl++
		case name == "systemctl" && (args[3] == "show" || args[3] == "is-active"):
		default:
			t.Fatalf("unexpected command: %s %v", name, args)
		}
		return f.run(ctx, name, args...)
	}
	f.OnGroups = func(int) { api++ }
	for _, tc := range []struct {
		state, proxy      string
		wantCurl, wantAPI int
	}{
		{"active", r.Proxy, 1, 1},
		{"active", "", 0, 1},
		{"inactive", "", 0, 0},
	} {
		curl, api, f.state, r.Proxy = 0, 0, tc.state, tc.proxy
		p, err = f.Inspect(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		if err = f.VerifyInstalled(ctx, p, r); err != nil || curl != tc.wantCurl || api != tc.wantAPI {
			t.Fatalf("state=%s proxy=%q curl=%d api=%d err=%v", tc.state, tc.proxy, curl, api, err)
		}
	}
}

func TestInterruptedSetup(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := Request{Unit: f.unit, Proxy: "http://127.0.0.1:7890", URL: "https://example.com/"}
	p, err := f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.MkdirAll(f.base(), 0755); err != nil {
		t.Fatal(err)
	}
	if err = f.saveOperation(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(p.Source, p.Active); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Inspect(ctx, r); err == nil {
		t.Fatal("interrupted initialization ignored")
	}
	r.Undo = true
	recovery, err := f.Inspect(ctx, r)
	if err != nil || !recovery.Recovery {
		t.Fatal(recovery, err)
	}
	if err = f.Apply(ctx, r, recovery.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(p.Active); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("active symlink survived", err)
	}
	if _, err = f.pending(); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("journal survived", err)
	}
}

func TestRejectWrapper(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(f.original, []byte("[Service]\nExecStart=/etc/sing-box/start.sh\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Inspect(context.Background(), Request{Unit: f.unit}); err == nil {
		t.Fatal("wrapper accepted")
	}
}

func TestProxyFailureRestoresOriginal(t *testing.T) {
	f := newFixture(t)
	originalRun := f.Run
	f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "curl" && f.restarts == 1 {
			return "", errors.New("connection refused")
		}
		return originalRun(ctx, name, args...)
	}
	ctx := context.Background()
	r := Request{Unit: f.unit, Proxy: "socks5h://127.0.0.1:7890", URL: "https://example.com/"}
	p, err := f.Inspect(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Apply(ctx, r, p.ID()); err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("probe failure lost: %v", err)
	}
	if f.restarts != 2 {
		t.Fatalf("expected original service restart, got %d", f.restarts)
	}
	for _, name := range []string{p.File, p.Active, f.journal()} {
		if _, err = os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(name, err)
		}
	}
}

func TestInitAutomaticSystemUnit(t *testing.T) {
	for _, exists := range []bool{true, false} {
		t.Run(fmt.Sprintf("exists-%t", exists), func(t *testing.T) {
			f := newFixture(t)
			f.unit = "sing-box.service"
			prepareCore(t, f.Root)
			f.state = "inactive"
			if !exists {
				f.original = ""
			}
			ctx := context.Background()
			r := Request{Unit: f.unit, AutoCreate: true, Binary: "/usr/bin/sing-box", ConfigDir: f.source}
			p, err := f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if p.Create == exists || p.Running || p.Enable {
				t.Fatalf("unexpected preview: %+v", p)
			}
			for _, path := range []string{p.File, p.Active, filepath.Join(f.base(), "systemd.json")} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("preview wrote %s", path)
				}
			}
			if err := f.Apply(ctx, r, p.ID()); err != nil {
				t.Fatal(err)
			}
			installed, err := f.Inspect(ctx, r)
			if err != nil || !installed.Installed || installed.Create != p.Create || installed.Command != p.Command {
				t.Fatal(installed, err)
			}
			if err := f.Apply(ctx, r, installed.ID()); err != nil {
				t.Fatal(err)
			}
			if f.restarts != 0 || f.enabled || f.state != "inactive" {
				t.Fatal("init changed service state")
			}
			r.Undo = true
			undo, err := f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.Apply(ctx, r, undo.ID()); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Lstat(p.File); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("undo left generated unit configuration")
			}
			if exists {
				if _, err = os.Stat(f.original); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestAutomaticInitRefusesChangedUnit(t *testing.T) {
	f := newFixture(t)
	f.unit = "sing-box.service"
	prepareCore(t, f.Root)
	vendor := f.original
	f.original = ""
	f.state = "inactive"
	ctx := context.Background()
	r := Request{Unit: f.unit, AutoCreate: true, Binary: "/usr/bin/sing-box", ConfigDir: f.source}
	preview, err := f.Inspect(ctx, r)
	if err != nil || !preview.Create {
		t.Fatal(preview, err)
	}
	f.original = vendor
	if err := f.Apply(ctx, r, preview.ID()); err == nil {
		t.Fatal("applied creation after a vendor unit appeared")
	}
	if err := os.WriteFile(vendor, []byte("[Service]\nExecStart=/usr/bin/env sing-box run\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err = f.Inspect(ctx, r); err == nil {
		t.Fatal("accepted an unrecognized custom launch command")
	}
	f.Run = func(context.Context, string, ...string) (string, error) {
		return "", errors.New("system bus unavailable")
	}
	if _, err = f.Inspect(ctx, r); err == nil {
		t.Fatal("interpreted bus failure as missing unit")
	}
}

func prepareCore(t *testing.T, root string) {
	t.Helper()
	dir := filepath.Join(root, "usr/bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sing-box"), nil, 0755); err != nil {
		t.Fatal(err)
	}
}
