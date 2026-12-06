package unitsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"golang.org/x/sys/unix"
)

// Apply rechecks the preview under a system-wide lock. Undo steps run in reverse
// order before systemd reloads the restored definition.
func (e Environment) Apply(ctx context.Context, r Request, id string) (err error) {
	if err = os.MkdirAll(e.base(), 0755); err != nil {
		return err
	}
	lock, err := e.lockBase()
	if err != nil {
		return err
	}
	defer lock.Close()
	return e.applyLocked(ctx, r, id)
}

func (e Environment) applyLocked(ctx context.Context, r Request, id string) (err error) {
	p, err := e.Inspect(ctx, r)
	if err != nil {
		return err
	}
	if p.ID() != id {
		return errors.New(i18n.T("setup.plan.stale"))
	}
	if p.Running && !p.ProfileRecovery && !(p.Undo && p.Create && !p.Recovery) && (r.Proxy == "" || r.URL == "") {
		return errors.New(i18n.T("setup.probe.args"))
	}
	if p.Recovery {
		return e.recoverOperation(ctx, r)
	}
	if p.Installed && !p.Undo {
		return e.verify(ctx, p, r, true)
	}
	account := "sing-box"
	if !p.Undo {
		if p.Create && e.Root == "/" {
			pid, x := existingCorePID(r.Binary)
			if x != nil {
				return x
			}
			if pid > 0 {
				return fmt.Errorf(i18n.T("setup.external.pid"), pid)
			}
		}
		if !p.Create {
			account, err = e.ctl(ctx, "show", "-p", "User", "--value", p.Unit)
			if err != nil {
				return err
			}
			account = strings.TrimSpace(account)
			if account == "" {
				account = "root"
			}
		}
		files, err := filepath.Glob(filepath.Join(p.Source, "*.json"))
		if err != nil || len(files) == 0 {
			return errors.New(i18n.T("setup.source.empty"))
		}

		if p.Running && !p.Create {
			if err = e.verify(ctx, p, r, false); err != nil {
				return fmt.Errorf(i18n.T("setup.baseline.failed"), err)
			}
		}
	}
	if p.Undo && !p.Create {
		account, err := e.profileAccount(ctx, p)
		if err != nil {
			return err
		}
		args := strings.Fields(p.Original)
		if len(args) < 2 {
			return errors.New(i18n.T("setup.command.missing"))
		}
		args[len(args)-1] = "check"
		if _, err = e.Run(ctx, "runuser", append([]string{"-u", account, "--"}, args...)...); err != nil {
			return fmt.Errorf(i18n.T("setup.source.invalid"), err)
		}
	}
	if err = e.saveOperation(ctx, p); err != nil {
		return err
	}
	var rollback []func() error
	var serviceChanged, runtimeChanged bool
	defer func() {
		if err == nil {
			if p.Undo && p.APIFile != "" {
				err = removeExisting(p.APIFile + ".undo")
			}
			if err == nil {
				err = os.Remove(e.journal())
			}
			return
		}
		recovery, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		var failures []error
		for i := len(rollback) - 1; i >= 0; i-- {
			failures = append(failures, rollback[i]())
		}
		if serviceChanged {
			_, e1 := e.ctl(recovery, "daemon-reload")
			failures = append(failures, e1)
			if runtimeChanged && p.Running && (!p.Create || p.Undo) {
				_, e1 = e.ctl(recovery, "restart", p.Unit)
				failures = append(failures, e1)
				if e1 == nil {
					previous := r
					if r.RollbackProxy != "" {
						previous.Proxy = r.RollbackProxy
					}
					failures = append(failures, e.verify(recovery, p, previous, p.Installed))
				}
			}
		}
		if failure := errors.Join(failures...); failure != nil {
			err = errors.Join(err, fmt.Errorf(i18n.T("recovery.incomplete"), failure))
		} else {
			err = errors.Join(err, os.Remove(e.journal()))
		}
	}()
	receipt := filepath.Join(e.base(), "systemd.json")
	// Write a complete file before publishing it, and never replace unrelated files.
	install := func(path string, b []byte) error {
		f, err := os.CreateTemp(filepath.Dir(path), ".sbm-*")
		if err != nil {
			return err
		}
		defer os.Remove(f.Name())
		_, err = f.Write(b)
		if err == nil {
			err = f.Chmod(0644)
		}
		err = errors.Join(err, f.Close())
		if err != nil {
			return err
		}
		if err = os.Link(f.Name(), path); err != nil {
			return err
		}
		rollback = append(rollback, func() error { return os.Remove(path) })
		return nil
	}
	remove := func(path string) error {
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if err = os.Remove(path); err != nil {
			return err
		}
		rollback = append(rollback, func() error { return os.WriteFile(path, b, 0644) })
		return nil
	}
	if !p.Undo {
		args := strings.Fields(p.Command)
		check := []string{args[0], "-D", args[2], "-C", p.Source}
		if p.APIFile != "" {
			gid, err := e.serviceGID(ctx, p, account)
			if err != nil {
				return err
			}
			if err = createControlFile(ctx, p, gid); err != nil {
				return err
			}
			rollback = append(rollback, func() error { return removeExisting(p.APIFile) })
			check = append(check, "-c", p.APIFile)
		}
		check = append(check, "check")
		if p.Create {
			_, err = e.Run(ctx, "systemd-run", append([]string{"--system", "--wait", "--pipe", "--collect", "--property=User=sing-box", "--property=StateDirectory=sing-box", "--"}, check...)...)
		} else {
			_, err = e.Run(ctx, "runuser", append([]string{"-u", account, "--"}, check...)...)
		}
		if err != nil {
			return err
		}
	}
	if p.Undo {
		if p.Create {
			enabled, _ := e.ctl(ctx, "is-enabled", p.Unit)
			if strings.TrimSpace(enabled) == "enabled" {
				if _, err = e.ctl(ctx, "disable", p.Unit); err != nil {
					return err
				}
				rollback = append(rollback, func() error { _, x := e.ctl(context.Background(), "enable", p.Unit); return x })
			}
			if p.Running {
				serviceChanged = true
				runtimeChanged = true
				if _, err = e.ctl(ctx, "stop", p.Unit); err != nil {
					return err
				}
			}
		}
		if err = remove(p.File); err != nil {
			return err
		}
	} else {
		if err = os.Symlink(p.Source, p.Active); err != nil {
			return err
		}
		rollback = append(rollback, func() error { return os.Remove(p.Active) })
		if err = os.MkdirAll(filepath.Dir(p.File), 0755); err != nil {
			return err
		}
		if err = install(p.File, []byte(p.content())); err != nil {
			return err
		}
	}
	serviceChanged = true
	if _, err = e.ctl(ctx, "daemon-reload"); err != nil {
		return err
	}
	if !p.Undo || !p.Create {
		expected := p.Command
		if p.Undo {
			expected = p.Original
		}
		cmd, x := e.ctl(ctx, "show", "-p", "ExecStart", "--value", p.Unit)
		if x != nil {
			return x
		}
		if !strings.Contains(cmd, "argv[]="+expected+" ;") {
			return errors.New(i18n.T("setup.command.rejected"))
		}
	}
	if p.Running && !(p.Undo && p.Create) {
		if p.Create {
			rollback = append(rollback, func() error { _, x := e.ctl(context.Background(), "stop", p.Unit); return x })
		}
		runtimeChanged = true
		if _, err = e.ctl(ctx, "restart", p.Unit); err != nil {
			return err
		}
		if err = e.verify(ctx, p, r, !p.Undo); err != nil {
			return err
		}
	}
	if p.Undo {
		target, x := os.Readlink(p.Active)
		if x != nil {
			return x
		}
		if err = os.Remove(p.Active); err != nil {
			return err
		}
		rollback = append(rollback, func() error { return os.Symlink(target, p.Active) })
		if p.APIFile != "" {
			backup := p.APIFile + ".undo"
			if _, x := os.Lstat(backup); !errors.Is(x, os.ErrNotExist) {
				return errors.New(i18n.T("recovery.fragment.exists"))
			}
			if err = os.Rename(p.APIFile, backup); err != nil {
				return err
			}
			rollback = append(rollback, func() error { return os.Rename(backup, p.APIFile) })
		}
		return remove(receipt)
	}
	if p.Create && p.Enable {
		rollback = append(rollback, func() error { _, x := e.ctl(context.Background(), "disable", p.Unit); return x })
		if _, err = e.ctl(ctx, "enable", p.Unit); err != nil {
			return err
		}
	}
	b, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	return install(receipt, b)
}

func (e Environment) serviceGID(ctx context.Context, p Plan, account string) (int, error) {
	var err error
	group := ""
	if !p.Create {
		group, err = e.ctl(ctx, "show", "-p", "Group", "--value", p.Unit)
		if err != nil {
			return 0, err
		}
		group = strings.TrimSpace(group)
	}
	if group == "" {
		group, err = e.Run(ctx, "id", "-g", "--", account)
		if err != nil {
			return 0, err
		}
	}
	gid, x := strconv.Atoi(strings.TrimSpace(group))
	if x != nil {
		g, x := user.LookupGroup(group)
		if x != nil {
			return 0, x
		}
		gid, x = strconv.Atoi(g.Gid)
		if x != nil {
			return 0, x
		}
	}
	return gid, nil
}

func checkSystemDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || info.Mode().Perm()&0022 != 0 || !ok || st.Uid != uint32(os.Geteuid()) {
		return errors.New(i18n.T("setup.dir.permissions"))
	}
	return nil
}

func (e Environment) lockBase() (*os.File, error) {
	if err := checkSystemDir(e.base()); err != nil {
		return nil, err
	}
	lock, err := os.Open(e.base())
	if err != nil {
		return nil, err
	}

	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf(i18n.T("setup.lock.busy"), err)
	}
	return lock, nil
}

// A service may run a locally supplied core with limited privileges. Do not
// execute that program as root for configuration merging or API requests.
func clientBinary(binary string) string {
	if os.Geteuid() != 0 {
		return binary
	}
	path, err := filepath.EvalSymlinks(binary)
	if err == nil && filepath.IsAbs(path) {
		for dir := path; ; dir = filepath.Dir(dir) {
			info, err := os.Stat(dir)
			if err != nil || info.Mode().Perm()&0022 != 0 {
				break
			}
			stat, ok := info.Sys().(*syscall.Stat_t)
			if !ok || stat.Uid != 0 {
				break
			}
			if dir == "/" {
				return path
			}
		}
	}
	return "/usr/bin/sing-box"
}

// Check for a running core before creating a second launcher for the same binary.
func existingCorePID(binary string) (int, error) {
	file, err := os.Stat(binary)
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		info, err := os.Stat(filepath.Join(dir, "exe"))
		if err == nil && os.SameFile(file, info) {
			return pid, nil
		}
		// A matching but unreadable process may be a system-owned core.
		if errors.Is(err, os.ErrPermission) {
			comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
			if strings.TrimSpace(string(comm)) == filepath.Base(binary) {
				return 0, fmt.Errorf(i18n.T("setup.external.unreadable"), pid)
			}
		}
	}
	return 0, nil
}
