package unitsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPackageRemovalRunningService(t *testing.T) {
	for _, tc := range []string{"restore", "rollback", "ambiguous"} {
		t.Run(tc, func(t *testing.T) {
			f := newFixture(t)
			ctx := context.Background()
			r := Request{Unit: f.unit, Proxy: "socks5h://127.0.0.1:8000", URL: "https://example.com/"}
			p, err := f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.Apply(ctx, r, p.ID()); err != nil {
				t.Fatal(err)
			}
			f.api.config = func(_ context.Context, _, dir, _ string) (controlConfig, error) {
				port := 8001
				if dir == p.Source {
					port = 8000
				}
				cfg := controlConfig{Inbounds: []probeInbound{{Type: "mixed", Listen: "127.0.0.1", Port: port}}}
				if tc == "ambiguous" {
					cfg.Inbounds = append(cfg.Inbounds, probeInbound{Type: "http", Listen: "::1", Port: 8888})
				}
				return cfg, nil
			}
			var probes []string
			f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
				if name == "curl" {
					probes = append(probes, args[slices.Index(args, "--proxy")+1])
				}
				return f.run(ctx, name, args...)
			}
			f.failNext = tc == "rollback"
			err = f.RemovePackage(ctx)
			switch tc {
			case "restore":
				if err != nil || !slices.Equal(probes, []string{r.Proxy}) {
					t.Fatalf("restore probes %v: %v", probes, err)
				}
				if _, err = f.receipt(); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("receipt still present", err)
				}
			case "rollback", "ambiguous":
				if err == nil {
					t.Fatal("removed package on failed restoration")
				}
				if tc == "rollback" && !slices.Equal(probes, []string{"socks5h://127.0.0.1:8001"}) {
					t.Fatal("did not verify managed port after rollback", probes)
				}
				if tc == "ambiguous" && (len(probes) != 0 || f.restarts != 1) {
					t.Fatal("changed service before resolving ambiguous port")
				}
				if _, err = f.receipt(); err != nil {
					t.Fatal("lost receipt", err)
				}
				if _, err = os.Readlink(p.Active); err != nil {
					t.Fatal("lost active profile", err)
				}
			}
		})
	}
}

func TestPackageRemovalWithoutReceipt(t *testing.T) {
	f := newFixture(t)
	f.Run = func(context.Context, string, ...string) (string, error) {
		t.Fatal("unexpected service operation")
		return "", nil
	}
	ctx := context.Background()
	if err := f.RemovePackage(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(f.base(), 0755); err != nil {
		t.Fatal(err)
	}
	if err := f.writeOperation(operation{}); err != nil {
		t.Fatal(err)
	}
	if err := f.RemovePackage(ctx); err == nil {
		t.Fatal("ignored pending transaction")
	}
}

func TestInitPreflight(t *testing.T) {
	for _, missing := range []string{"core", "account", "config"} {
		t.Run(missing, func(t *testing.T) {
			f := newFixture(t)
			f.original, f.unit = "", "sing-box.service"
			if missing != "core" {
				prepareCore(t, f.Root)
			}
			if missing == "account" {
				f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
					if name == "id" {
						return "", errors.New("unknown user")
					}
					return f.run(ctx, name, args...)
				}
			}
			if missing == "config" {
				f.source = t.TempDir()
			}
			r := Request{Unit: f.unit, Binary: "/usr/bin/sing-box", ConfigDir: f.source, AutoCreate: true}
			if _, err := f.Inspect(context.Background(), r); err == nil {
				t.Fatalf("accepted missing %s", missing)
			}
			if _, err := os.Stat(filepath.Join(f.Root, "etc/sbm")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("preflight touched system state", err)
			}
		})
	}
}
