//go:build linux

package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"golang.org/x/sys/unix"
)

type Store struct {
	configDir string
}

func UserStore() (Store, error) {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(dir) {
		home, err := os.UserHomeDir()
		if err != nil {
			return Store{}, err
		}
		dir = filepath.Join(home, ".config")
	}
	return Store{configDir: filepath.Join(dir, "sbm")}, nil
}

func readJSON(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, value); err != nil {
		return fmt.Errorf(i18n.T("store.read"), path, err)
	}
	return nil
}

// Replace only a complete file, keeping the old version on a failed write.
func writeJSON(path string, value any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".sbm-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	encoder := json.NewEncoder(f)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(value)
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func (s Store) binding() (*Binding, error) {
	var b Binding
	err := readJSON(filepath.Join(s.configDir, "binding.json"), &b)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, b.validate()
}

func tryLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// Closing the descriptor releases the kernel lock, including on CLI crashes.
// Keep the file itself in place so concurrent commands lock the same inode.
func (s Store) lock(ctx context.Context) (*os.File, error) {
	if err := os.MkdirAll(s.configDir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(s.configDir, "operation.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	for {
		locked, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if locked {
			return f, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, fmt.Errorf(i18n.T("store.lock.wait"), ctx.Err())
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// Binding reads the selected target without querying or starting it.
func (s Store) Binding() (*Binding, error) { return s.binding() }

// ForgetService clears only a binding to the unit that was removed.
func (s Store) ForgetService(ctx context.Context, unit string) error {
	lock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	b, err := s.binding()
	if err != nil {
		return err
	}
	if b != nil && b.Unit == unit {
		return os.Remove(filepath.Join(s.configDir, "binding.json"))
	}
	return nil
}

// Preferences are per user, independent of any sing-box binding.
type Preferences struct {
	Language string `json:"language"`
}

func (s Store) Preferences() (Preferences, error) {
	p := Preferences{Language: "auto"}
	err := readJSON(filepath.Join(s.configDir, "settings.json"), &p)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	return p, err
}

func (s Store) SavePreferences(p Preferences) error {
	return writeJSON(filepath.Join(s.configDir, "settings.json"), p)
}
