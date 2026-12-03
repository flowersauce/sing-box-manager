//go:build linux

package unitsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

type operation struct {
	Plan            Plan
	PreviousReceipt json.RawMessage
	PreviousTarget  string
	NextTarget      string `json:",omitempty"`
	UpdateBackup    string `json:",omitempty"`
	OldHash         string `json:",omitempty"`
	WasEnabled      bool
}

func (e Environment) journal() string { return filepath.Join(e.base(), "pending.json") }
func (e Environment) pending() (operation, error) {
	var op operation
	b, err := os.ReadFile(e.journal())
	if err == nil {
		err = json.Unmarshal(b, &op)
	}
	return op, err
}

// Publish the complete snapshot before the first system configuration change.
func (e Environment) saveOperation(ctx context.Context, p Plan) error {
	op := operation{Plan: p}
	if p.Installed {
		var err error
		op.PreviousReceipt, err = os.ReadFile(filepath.Join(e.base(), "systemd.json"))
		if err != nil {
			return err
		}
		op.PreviousTarget, err = os.Readlink(p.Active)
		if err != nil {
			return err
		}
		if p.Create {
			value, x := e.ctl(ctx, "is-enabled", p.Unit)
			switch strings.TrimSpace(value) {
			case "enabled":
				op.WasEnabled = true
			case "disabled":
			default:
				return fmt.Errorf(i18n.T("recovery.enabled.unknown"), value, x)
			}
		}
	}
	return e.writeOperation(op)
}
func (e Environment) writeOperation(op operation) error {
	b, err := json.Marshal(op)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(e.base(), ".transaction-")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err != nil {
		return err
	}
	// Preview must be readable before privilege escalation.
	if err = os.Chmod(tmp.Name(), 0644); err != nil {
		return err
	}
	return os.Link(tmp.Name(), e.journal())
}

func removeExisting(path string) error {
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// A killed initializer cannot run its deferred rollback. Restore the recorded
// state on explicit recovery, leaving the journal intact until verification.
func (e Environment) recoverOperation(ctx context.Context, r Request) error {
	op, err := e.pending()
	if err != nil {
		return err
	}
	p := op.Plan
	if op.UpdateBackup != "" {
		return e.restoreUpdate(ctx, op, r)
	}
	if op.NextTarget != "" {
		return e.restoreProfile(ctx, op, r)
	}
	content, err := os.ReadFile(p.File)
	exists := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if exists && string(content) != p.content() {
		return errors.New(i18n.T("recovery.unit.drift"))
	}
	link, err := os.Readlink(p.Active)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if link != "" && link != p.Source && link != op.PreviousTarget {
		return errors.New(i18n.T("recovery.active.review"))
	}
	if p.APIFile != "" && p.Undo && !exists && link == "" {
		// The receipt is removed last, committing undo. Finish credential cleanup
		// if power was lost between that point and journal removal.
		if _, x := os.Lstat(filepath.Join(e.base(), "systemd.json")); errors.Is(x, os.ErrNotExist) {
			if err = removeExisting(p.APIFile + ".undo"); err != nil {
				return err
			}
			return os.Remove(e.journal())
		}
	}
	if p.APIFile != "" {
		if !p.Installed {
			if err = removeExisting(p.APIFile); err != nil {
				return err
			}
		} else if _, x := os.Lstat(p.APIFile + ".undo"); x == nil {
			if _, x = os.Lstat(p.APIFile); !errors.Is(x, os.ErrNotExist) {
				return errors.New(i18n.T("recovery.control.drift"))
			}
			if err = os.Rename(p.APIFile+".undo", p.APIFile); err != nil {
				return err
			}
		}
	}
	if p.Installed {
		if link == "" {
			if err = os.Symlink(op.PreviousTarget, p.Active); err != nil {
				return err
			}
		}
		if !exists {
			if err = os.WriteFile(p.File, []byte(p.content()), 0644); err != nil {
				return err
			}
		}
	} else {
		if p.Create && exists {
			if _, err = e.ctl(ctx, "daemon-reload"); err != nil {
				return err
			}
			if _, err = e.ctl(ctx, "stop", p.Unit); err != nil {
				return err
			}
			if _, err = e.ctl(ctx, "disable", p.Unit); err != nil {
				return err
			}
		}
		if err = removeExisting(p.File); err != nil {
			return err
		}
		if err = removeExisting(p.Active); err != nil {
			return err
		}
	}
	if _, err = e.ctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if p.Installed && p.Create && op.WasEnabled {
		if _, err = e.ctl(ctx, "enable", p.Unit); err != nil {
			return err
		}
	}
	if p.Running && (!p.Create || p.Installed) {
		if _, err = e.ctl(ctx, "restart", p.Unit); err != nil {
			return err
		}
		if err = e.verify(ctx, p, r, p.Installed); err != nil {
			return err
		}
	}
	receipt := filepath.Join(e.base(), "systemd.json")
	if p.Installed {
		err = os.WriteFile(receipt, op.PreviousReceipt, 0644)
	} else {
		err = removeExisting(receipt)
	}
	if err != nil {
		return err
	}
	return os.Remove(e.journal())
}
