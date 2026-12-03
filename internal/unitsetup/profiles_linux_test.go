package unitsetup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProfileLifecycle(t *testing.T) {
	for _, state := range []string{"inactive", "active"} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t)
			f.state = state
			ctx := context.Background()
			r := Request{Unit: f.unit, Proxy: "http://127.0.0.1:7890", URL: "https://example.com/"}
			p, err := f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			if err = f.Apply(ctx, r, p.ID()); err != nil {
				t.Fatal(err)
			}
			p, err = f.Inspect(ctx, r)
			if err != nil {
				t.Fatal(err)
			}
			n := f.restarts
			c := ProfileChange{Action: "import", Name: "工作 1", PlanID: p.ID(), Previous: OriginalProfile, Request: r, Config: []byte("{ }")}
			before := func() {
				t.Helper()
				target, err := os.Readlink(p.Active)
				if err != nil || target != f.source {
					t.Fatalf("active=%s err=%v", target, err)
				}
			}
			if err = f.ChangeProfile(ctx, c); err != nil {
				t.Fatal(err)
			}
			if err = f.ChangeProfile(ctx, c); err == nil {
				t.Fatal("duplicate import")
			}
			before()
			list, err := f.Profiles(p)
			if err != nil || !slices.Equal(list, []Profile{{Name: OriginalProfile, Active: true, dir: p.Source}, {Name: c.Name, dir: f.profileDir(p, c.Name)}}) || f.restarts != n {
				t.Fatal(list, err, f.restarts)
			}
			{
				path := filepath.Join(f.library(p), c.Name, "config.json")
				b, err := os.ReadFile(path)
				if err != nil || string(b) != string(c.Config) {
					t.Fatal("configuration copy", path, err)
				}
				info, err := os.Stat(path)
				if err != nil || info.Mode().Perm()&0037 != 0 {
					t.Fatal("configuration permissions", info, err)
				}
			}
			edit := c
			edit.Action, edit.NewName, edit.Source = "edit", "renamed", "https://example.test/config"
			if err := f.ChangeProfile(ctx, edit); err != nil {
				t.Fatal(err)
			}
			list, err = f.Profiles(p)
			if err != nil || len(list) != 2 || list[1].Name != edit.NewName || list[1].Source != edit.Source || list[1].dir != f.profileDir(p, c.Name) {
				t.Fatal(list, err)
			}
			edit.Name, edit.NewName, edit.PreviousSource = edit.NewName, c.Name, edit.Source
			if err := f.ChangeProfile(ctx, edit); err != nil {
				t.Fatal(err)
			}
			invalid := c
			invalid.Name = "invalid"
			invalid.Config = nil
			if err = f.ChangeProfile(ctx, invalid); err == nil {
				t.Fatal("accepted empty profile")
			}
			invalid.Config = c.Config
			f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
				if name == "runuser" {
					return "", errors.New("sing-box check failed")
				}
				return f.run(ctx, name, args...)
			}
			if err = f.ChangeProfile(ctx, invalid); err == nil {
				t.Fatal("accepted invalid config")
			}
			if _, err = os.Stat(filepath.Join(f.library(p), "invalid")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("published invalid profile", err)
			}
			f.Run = f.run
			c.Action = "select"
			if err = f.ChangeProfile(ctx, c); err != nil {
				t.Fatal(err)
			}
			if state == "active" {
				n++
			}
			wantPath := filepath.Join(f.library(p), c.Name)
			target, err := os.Readlink(p.Active)
			if err != nil || target != wantPath || f.restarts != n {
				t.Fatal(target, err, f.restarts)
			}
			if err = f.ChangeProfile(ctx, c); err == nil {
				t.Fatal("accepted stale preview")
			}
			c.Previous = c.Name
			remove := c
			remove.Action = "remove"
			if err = f.ChangeProfile(ctx, remove); err == nil {
				t.Fatal("removed an active profile")
			}
			remove.Name = OriginalProfile
			if err = f.ChangeProfile(ctx, remove); err == nil {
				t.Fatal("removed original")
			}
			if err = f.ChangeProfile(ctx, c); err != nil || f.restarts != n {
				t.Fatal("idempotent switch", err)
			}
			c.Name = OriginalProfile
			if err = f.ChangeProfile(ctx, c); err != nil {
				t.Fatal(err)
			}
			before()
			if state == "active" {
				n++
			}
			if f.state != state || f.restarts != n {
				t.Fatal(f.state, f.restarts)
			}
			c.Previous, c.Name = OriginalProfile, "工作 1"
			if state == "active" {
				f.failNext = true
				if err = f.ChangeProfile(ctx, c); err == nil || !strings.Contains(err.Error(), "已恢复") {
					t.Fatal("restart rollback", err)
				}
				before()
				// Interrupt the target's data-plane verification. Rollback must use
				// the previous proxy address and an independent context.
				c.PreviousProxy = "http://127.0.0.1:7889"
				failed, cancel := context.WithCancel(ctx)
				defer cancel()
				f.Run = func(ctx context.Context, name string, args ...string) (string, error) {
					if name == "curl" {
						target, _ := os.Readlink(p.Active)
						if target == wantPath {
							if !slices.Contains(args, c.Proxy) {
								t.Fatal("wrong target proxy")
							}
							cancel()
							return "", context.Canceled
						}
						if !slices.Contains(args, c.PreviousProxy) {
							t.Fatal("wrong previous proxy")
						}
					}
					return f.run(ctx, name, args...)
				}
				if err = f.ChangeProfile(failed, c); err == nil || !strings.Contains(err.Error(), "已恢复") {
					t.Fatal("proxy rollback", err)
				}
				before()
				f.Run = f.run
			}
			// Simulate a killed helper after changing the symlink, before verification.
			if err = f.writeOperation(operation{Plan: p, PreviousTarget: p.Source, NextTarget: wantPath}); err != nil {
				t.Fatal(err)
			}
			if err = replaceActive(p.Active, wantPath); err != nil {
				t.Fatal(err)
			}
			if _, err = f.Inspect(ctx, r); err == nil {
				t.Fatal("ignored interrupted switch")
			}
			r.Undo = true
			recoverPlan, err := f.Inspect(ctx, r)
			if err != nil || !recoverPlan.Recovery {
				t.Fatal(recoverPlan, err)
			}
			if err = f.Apply(ctx, r, recoverPlan.ID()); err != nil {
				t.Fatal(err)
			}
			before()
			if _, err = f.receipt(); err != nil {
				t.Fatal("lost receipt")
			}
			// Older releases imported multiple JSON fragments per named profile.
			if err = os.WriteFile(filepath.Join(wantPath, "part2.json"), []byte("{}"), 0600); err != nil {
				t.Fatal(err)
			}
			remove.Name, remove.Previous = c.Name, OriginalProfile
			n = f.restarts
			if err = f.ChangeProfile(ctx, remove); err != nil {
				t.Fatal(err)
			}
			list, err = f.Profiles(p)
			if err != nil || !slices.Equal(list, []Profile{{Name: OriginalProfile, Active: true, dir: p.Source}}) || n != f.restarts {
				t.Fatal(list, err)
			}
			before()
			if data, err := os.ReadFile(filepath.Join(f.source, "part.json")); err != nil || string(data) != "{}" {
				t.Fatal("original modified", err)
			}
		})
	}
}
