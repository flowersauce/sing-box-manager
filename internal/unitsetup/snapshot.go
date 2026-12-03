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
)

// The receipt reserves the destination before publishing any files. A retry
// resumes the same import, even if the active link has already been replaced.
func (e Environment) snapshot(ctx context.Context, p Plan) error {
	if p.ProfilesReady {
		return nil
	}
	record, err := e.receipt()
	if err != nil {
		return err
	}
	save := func() error {
		data, err := json.MarshalIndent(record, "", "  ")
		if err != nil {
			return err
		}
		file, err := os.CreateTemp(e.base(), ".receipt-")
		if err != nil {
			return err
		}
		defer os.Remove(file.Name())
		_, err = file.Write(data)
		if err == nil {
			err = file.Chmod(0644)
		}
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		return os.Rename(file.Name(), filepath.Join(e.base(), "systemd.json"))
	}
	if record.PendingProfile == "" {
		items, err := e.Profiles(p)
		if err != nil {
			return err
		}
		used := map[string]bool{}
		for _, item := range items {
			if item.dir != p.Source {
				used[item.Name] = true
			}
		}
		for i := 1; ; i++ {
			name := OriginalProfile
			if i > 1 {
				name = fmt.Sprintf("original-%d", i)
			}
			_, err := os.Lstat(filepath.Join(e.library(p), name))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			if !used[name] && errors.Is(err, os.ErrNotExist) {
				record.PendingProfile = name
				break
			}
		}
		if err := save(); err != nil {
			return err
		}
	}
	dest := filepath.Join(e.library(p), record.PendingProfile)
	if _, err := os.Stat(dest); errors.Is(err, os.ErrNotExist) {
		args := strings.Fields(p.Command)
		data, err := mergeConfig(ctx, args[0], p.Source, args[2])
		if err != nil {
			return err
		}
		if err = e.importProfile(ctx, p, dest, ProfileChange{Name: record.PendingProfile, Config: data, Source: filepath.Join(dest, "config.json")}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	active, err := os.Readlink(p.Active)
	if err != nil {
		return err
	}
	if active == p.Source {
		if err = replaceActive(p.Active, dest); err != nil {
			return err
		}
	}
	record.PendingProfile = ""
	record.ProfilesReady = true
	return save()
}
