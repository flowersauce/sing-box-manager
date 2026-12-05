//go:build linux

package unitsetup

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

func (p Profile) Content() ([]byte, error) { return os.ReadFile(filepath.Join(p.dir, "config.json")) }
func ContentHash(b []byte) string          { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func (e Environment) updateProfile(ctx context.Context, p Plan, dir string, c ProfileChange) error {
	for _, d := range []string{filepath.Dir(e.library(p)), e.library(p), dir} {
		if err := checkSystemDir(d); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !slices.Contains([]string{"config.json", "sbm-api.json", ".sbm-profile"}, entry.Name()) {
			return errors.New(i18n.T("update.extra.files"))
		}
	}
	data, err := (Profile{dir: dir}).Content()
	if err != nil {
		return err
	}
	if ContentHash(data) != c.ExpectedHash {
		return errors.New(i18n.T("update.content.stale"))
	}
	if ContentHash(c.Config) == c.ExpectedHash {
		return nil
	}
	tmp, err := os.MkdirTemp(e.library(p), ".update-")
	if err != nil {
		return err
	}
	cleanup := true
	defer func() {
		if cleanup {
			os.RemoveAll(tmp)
		}
	}()
	backup := filepath.Join(tmp, "profile")
	e.stage(i18n.T("update.validating"))
	if err = e.importProfile(ctx, p, backup, c); err != nil {
		return err
	}
	if !p.Running || c.Previous != c.Name {
		return exchangeDirs(dir, backup)
	}
	if c.Proxy == "" || c.URL == "" {
		return errors.New(i18n.T("update.probe.missing"))
	}
	previous := c.Request
	if c.PreviousProxy != "" {
		previous.Proxy = c.PreviousProxy
	}
	if err = e.verify(ctx, p, previous, true); err != nil {
		return fmt.Errorf(i18n.T("update.baseline.failed"), err)
	}
	client, err := e.ClientForPlan(ctx, p)
	if err != nil {
		return err
	}
	groups, err := client.Summaries(ctx)
	if err != nil {
		return err
	}
	selections := map[string]string{}
	for _, g := range groups {
		if g.Type == "selector" {
			selections[g.Tag] = g.Selected
		}
	}
	saved, err := json.Marshal(selections)
	if err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(tmp, "selections"), saved, 0600); err != nil {
		return err
	}
	op := operation{Plan: p, PreviousTarget: dir, UpdateBackup: backup, OldHash: c.ExpectedHash}
	if err = e.writeOperation(op); err != nil {
		return err
	}
	cleanup = false
	if err = exchangeDirs(dir, backup); err != nil {
		removeErr := os.Remove(e.journal())
		cleanup = removeErr == nil
		return errors.Join(err, removeErr)
	}
	err = e.restartUpdated(ctx, p, c.Request, selections)
	if err == nil {
		err = os.Remove(e.journal())
		cleanup = err == nil
		return err
	}
	recovery, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	e.stage(i18n.T("update.restoring"))
	if x := e.restoreUpdate(recovery, op, previous); x != nil {
		return fmt.Errorf(i18n.T("update.rollback.failed"), err, x)
	}
	return fmt.Errorf(i18n.T("update.rollback.ok"), c.Name, err)
}
func (e Environment) restoreUpdate(ctx context.Context, op operation, r Request) error {
	link, err := os.Readlink(op.Plan.Active)
	if err != nil {
		return err
	}
	if link != op.PreviousTarget {
		return errors.New(i18n.T("update.active.changed"))
	}
	data, err := (Profile{dir: link}).Content()
	if err != nil {
		return err
	}
	if ContentHash(data) != op.OldHash {
		old, err := (Profile{dir: op.UpdateBackup}).Content()
		if err != nil {
			return err
		}
		if ContentHash(old) != op.OldHash {
			return errors.New(i18n.T("update.backup.changed"))
		}
		if err := exchangeDirs(link, op.UpdateBackup); err != nil {
			return err
		}
	}
	tmp := filepath.Dir(op.UpdateBackup)
	saved, err := os.ReadFile(filepath.Join(tmp, "selections"))
	if err != nil {
		return err
	}
	var sel map[string]string
	if err = json.Unmarshal(saved, &sel); err != nil {
		return err
	}
	if err = e.restartUpdated(ctx, op.Plan, r, sel); err != nil {
		return err
	}
	if err = os.Remove(e.journal()); err != nil {
		return err
	}
	return os.RemoveAll(tmp)
}
func (e Environment) restartUpdated(ctx context.Context, p Plan, r Request, selections map[string]string) error {
	e.stage(i18n.T("profile.restarting"))
	if _, err := e.ctl(ctx, "restart", p.Unit); err != nil {
		return fmt.Errorf(i18n.T("profile.restart.failed"), err)
	}
	client, err := e.ClientForPlan(ctx, p)
	if err != nil {
		return err
	}
	deadline := time.Now().Add(45 * time.Second)
	var groups []Group
	for {
		groups, err = client.Summaries(ctx)
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	for _, g := range groups {
		node := selections[g.Tag]
		if g.Type != "selector" || node == "" || node == g.Selected {
			continue
		}
		members, err := client.Members(ctx, g.Tag)
		if err != nil {
			return err
		}
		if slices.ContainsFunc(members, func(n Node) bool { return n.Tag == node }) {
			if _, err = client.Select(ctx, g.Tag, node); err != nil {
				return err
			}
		}
	}
	e.stage(i18n.T("update.verifying"))
	if err := e.verifyUntil(ctx, p, r, true, deadline); err != nil {
		return fmt.Errorf(i18n.T("update.verify.failed"), err)
	}
	return nil
}
