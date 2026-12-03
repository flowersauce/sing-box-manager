package unitsetup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

// RemovePackage runs in pacman's target root, before package files disappear.
func (e Environment) RemovePackage(ctx context.Context) error {
	lock, err := e.lockBase()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lock.Close()
	if _, err := e.pending(); err == nil {
		return errors.New(i18n.T("uninstall.pending"))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	record, err := e.receipt()
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err == nil {
		r := Request{Unit: record.Unit, Undo: true, URL: "https://example.com/"}
		p, err := e.Inspect(ctx, r)
		if err != nil {
			return err
		}
		if p.Recovery {
			return errors.New(i18n.T("uninstall.recover"))
		}
		if p.Running && !p.Create {
			probe := func(dir string) (string, error) {
				entry := p
				entry.Active = dir
				urls, err := e.ProbeCandidates(ctx, entry, "")
				if err != nil {
					return "", err
				}
				if len(urls) != 1 {
					return "", errors.New(i18n.T("uninstall.proxy.required"))
				}
				return urls[0], nil
			}
			r.Proxy, err = probe(p.Source)
			if err != nil {
				return err
			}
			r.RollbackProxy, err = probe(p.Active)
			if err != nil {
				return err
			}
		}
		fmt.Fprintln(os.Stderr, i18n.T("uninstall.undoing"), p.Unit)
		if err = e.applyLocked(ctx, r, p.ID()); err != nil {
			return err
		}
	}
	profiles := filepath.Join(e.base(), "profiles")
	if _, err := os.Stat(profiles); err == nil {
		fmt.Fprintln(os.Stderr, i18n.T("uninstall.retained"), profiles)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
