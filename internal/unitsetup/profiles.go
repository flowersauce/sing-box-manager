//go:build linux

package unitsetup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

const OriginalProfile = "original"

var profileName = regexp.MustCompile(`^[\pL\pN][\pL\pN_. -]*$`)

func ValidateProfileName(name string) error {
	if !profileName.MatchString(name) || strings.TrimSpace(name) != name {
		return errors.New(i18n.T("profile.name.invalid"))
	}
	return nil
}

type Profile struct {
	Name   string `json:"name"`
	Active bool   `json:"active"`
	Source string `json:"-"`
	dir    string
}

// ProfileChange carries the caller's snapshot through sudo, so the helper never
// opens an import path using elevated privileges.
type ProfileChange struct {
	ShowProgress                   bool `json:",omitempty"`
	Action, Name, PlanID, Previous string
	Request
	PreviousProxy, NewName, Source, PreviousSource string
	ExpectedHash                                   string
	Config                                         []byte
}

func (e Environment) library(p Plan) string { return filepath.Join(e.base(), "profiles", p.Unit) }

func (e Environment) profileDir(p Plan, name string) string {
	if name == OriginalProfile && !p.ProfilesReady {
		return p.Source
	}
	return filepath.Join(e.library(p), name)
}

func (e Environment) Profiles(p Plan) ([]Profile, error) {
	if !p.Installed {
		return nil, errors.New(i18n.T("init.required"))
	}
	active, err := os.Readlink(p.Active)
	if err != nil {
		return nil, err
	}
	var profiles []Profile
	found := false
	if !p.ProfilesReady {
		found = active == p.Source
		profiles = append(profiles, Profile{Name: OriginalProfile, Active: found, dir: p.Source})
	}
	dir := e.library(p)
	entries, err := os.ReadDir(dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() && profileName.MatchString(entry.Name()) {
			current := active == filepath.Join(dir, entry.Name())
			found = found || current
			item := Profile{Name: entry.Name(), Active: current, dir: filepath.Join(dir, entry.Name())}
			data, err := os.ReadFile(filepath.Join(item.dir, ".sbm-profile"))
			if err == nil {
				var m metadata
				if err = json.Unmarshal(data, &m); err != nil {
					return nil, err
				}
				item.Name, item.Source = m.Name, m.Source
			} else if !errors.Is(err, os.ErrNotExist) {
				return nil, err
			}
			profiles = append(profiles, item)
		}
	}
	if !found {
		return nil, errors.New(i18n.T("profile.active.unknown"))
	}
	return profiles, nil
}

func (e Environment) ChangeProfile(ctx context.Context, c ProfileChange) error {
	if err := ValidateProfileName(c.Name); err != nil {
		return err
	}
	lock, err := e.lockBase()
	if err != nil {
		return err
	}
	defer lock.Close()
	p, err := e.Inspect(ctx, Request{Unit: c.Unit})
	if err != nil {
		return err
	}
	if !p.Installed || p.ID() != c.PlanID {
		return errors.New(i18n.T("profile.setup.changed"))
	}
	if c.Action == "snapshot" {
		return e.snapshot(ctx, p)
	}
	if p.PendingProfile != "" {
		return errors.New(i18n.T("profile.snapshot.incomplete"))
	}
	profiles, err := e.Profiles(p)
	if err != nil {
		return err
	}
	dest := e.profileDir(p, c.Name)
	exists := false
	for _, item := range profiles {
		if item.Active && item.Name != c.Previous {
			return errors.New(i18n.T("profile.active.stale"))
		}
		if item.Name == c.Name {
			if (c.Action == "edit" || c.Action == "update") && item.Source != c.PreviousSource {
				return errors.New(i18n.T("profile.source.stale"))
			}
			dest = item.dir
			exists = true
		}
	}
	switch c.Action {
	case "import":
		if exists {
			return fmt.Errorf(i18n.T("profile.exists"), c.Name)
		}
		if _, err := os.Lstat(dest); err == nil {
			id, err := os.CreateTemp(e.library(p), "profile-")
			if err != nil {
				return err
			}
			dest = id.Name()
			id.Close()
			if err = os.Remove(dest); err != nil {
				return err
			}
		}
		return e.importProfile(ctx, p, dest, c)
	case "update":
		if !exists || dest == p.Source || c.Source != c.PreviousSource || c.Source == "" {
			return errors.New(i18n.T("profile.source.gone"))
		}
		return e.updateProfile(ctx, p, dest, c)
	case "edit":
		if !exists || dest == p.Source {
			return errors.New(i18n.T("profile.imported.required"))
		}
		if err := ValidateProfileName(c.NewName); err != nil {
			return err
		}
		for _, item := range profiles {
			if item.Name == c.NewName && c.NewName != c.Name {
				return errors.New(i18n.T("profile.name.taken"))
			}
		}
		account, err := e.profileAccount(ctx, p)
		if err != nil {
			return err
		}
		gid, err := e.serviceGID(ctx, p, account)
		if err != nil {
			return err
		}
		return saveMetadata(ctx, dest, c.NewName, c.Source, gid)
	case "select", "remove":
		if c.Action == "remove" && (dest == p.Source || c.Name == c.Previous) {
			return errors.New(i18n.T("profile.protected"))
		}
		if !exists {
			return fmt.Errorf(i18n.T("profile.missing"), c.Name)
		}
		if c.Name == c.Previous {
			return nil
		}
		if dest != p.Source {
			dir := e.library(p)
			for _, path := range []string{filepath.Dir(dir), dir, dest} {
				if err := checkSystemDir(path); err != nil {
					return err
				}
			}
		}
		if c.Action == "remove" {
			return removeProfile(p, dest)
		}
		return e.switchProfile(ctx, p, dest, c)
	}
	return errors.New(i18n.T("profile.action.invalid"))
}

func removeProfile(p Plan, dest string) error {
	// The old configuration directory may itself be a symlink into the library.
	original, err := os.Stat(p.Source)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	target, err := os.Stat(dest)
	if err != nil {
		return err
	}
	active, err := os.Stat(p.Active)
	if err != nil {
		return err
	}
	if original != nil && os.SameFile(original, target) || os.SameFile(active, target) {
		return errors.New(i18n.T("profile.directory.protected"))
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || (!strings.HasSuffix(entry.Name(), ".json") && entry.Name() != ".sbm-profile") {
			return errors.New(i18n.T("profile.directory.extra"))
		}
	}
	trash, err := os.MkdirTemp(filepath.Dir(dest), ".remove-")
	if err != nil {
		return err
	}
	if err = os.Rename(dest, filepath.Join(trash, "profile")); err != nil {
		return errors.Join(err, os.Remove(trash))
	}
	return os.RemoveAll(trash)
}

func (e Environment) profileAccount(ctx context.Context, p Plan) (string, error) {
	account, err := e.ctl(ctx, "show", "-p", "User", "--value", p.Unit)
	if err != nil {
		return "", err
	}
	account = strings.TrimSpace(account)
	if account == "" {
		account = "root"
	}
	return account, nil
}

func (e Environment) checkProfile(ctx context.Context, p Plan, dir, account string) error {
	args := strings.Fields(p.Command)
	check := []string{args[0], "-D", args[2], "-C", dir}
	if p.APIFile != "" {
		check = append(check, "-c", p.APIFile)
	}
	check = append(check, "check")
	group, err := e.ctl(ctx, "show", "-p", "Group", "--value", p.Unit)
	if err != nil {
		return err
	}
	group = strings.TrimSpace(group)
	if p.Create || group != "" {
		opts := []string{"--system", "--wait", "--pipe", "--collect", "--property=User=" + account}
		if p.Create {
			opts = append(opts, "--property=StateDirectory=sing-box")
		}
		if group != "" {
			opts = append(opts, "--property=Group="+group)
		}
		_, err = e.Run(ctx, "systemd-run", append(append(opts, "--"), check...)...)
	} else {
		_, err = e.Run(ctx, "runuser", append([]string{"-u", account, "--"}, check...)...)
	}
	if err != nil {
		return fmt.Errorf(i18n.T("profile.validation.failed"), err)
	}
	p.Active = dir
	return e.planAPI(ctx, &p)
}

func (e Environment) importProfile(ctx context.Context, p Plan, dest string, c ProfileChange) error {
	config := c.Config
	if len(config) == 0 {
		return errors.New(i18n.T("profile.file.empty"))
	}
	account, err := e.profileAccount(ctx, p)
	if err != nil {
		return err
	}
	gid, err := e.serviceGID(ctx, p, account)
	if err != nil {
		return err
	}
	dir := e.library(p)
	for _, path := range []string{filepath.Dir(dir), dir} {
		err := os.Mkdir(path, 0755)
		if err == nil {
			err = os.Chmod(path, 0755)
		} else if errors.Is(err, os.ErrExist) {
			err = checkSystemDir(path)
		}
		if err != nil {
			return err
		}
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		if err != nil {
			return err
		}
		return fmt.Errorf(i18n.T("profile.path.exists"), dest)
	}
	stage, err := os.MkdirTemp(dir, ".import-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := writeProfileFile(ctx, filepath.Join(stage, "config.json"), config, gid); err != nil {
		return err
	}
	if p.APIFile == "" {
		if err = e.inheritProfileAPI(ctx, p, stage, gid); err != nil {
			return err
		}
	}
	if err = os.Chmod(stage, 0755); err != nil {
		return err
	}
	if err = e.checkProfile(ctx, p, stage, account); err != nil {
		return err
	}
	if err := saveMetadata(ctx, stage, c.Name, c.Source, gid); err != nil {
		return err
	}
	return os.Rename(stage, dest)
}

type metadata struct{ Name, Source string }

func saveMetadata(ctx context.Context, dir, name, source string, gid int) error {
	data, err := json.Marshal(metadata{name, source})
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(dir, ".edit-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	file := filepath.Join(tmp, "metadata")
	if err := writeProfileFile(ctx, file, data, gid); err != nil {
		return err
	}
	return os.Rename(file, filepath.Join(dir, ".sbm-profile"))
}

func writeProfileFile(ctx context.Context, path string, data []byte, gid int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil && gid != os.Getegid() {
		err = f.Chown(-1, gid)
	}
	if err == nil {
		err = f.Chmod(0640)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = grantCallerRead(ctx, path); err != nil {
		return err
	}
	return nil
}

// A service initialized with its own native API has no separate -c fragment.
// Preserve that interface in an imported copy which does not define one.
func (e Environment) inheritProfileAPI(ctx context.Context, p Plan, stage string, gid int) error {
	args := strings.Fields(p.Command)
	read := func(dir string) (controlConfig, error) { return e.api.config(ctx, args[0], dir, args[2]) }
	candidate, err := read(stage)
	if err != nil {
		return err
	}
	endpoint, _, err := candidate.existing()
	if err != nil || endpoint != "" {
		return err
	}
	current, err := read(p.Active)
	if err != nil {
		return err
	}
	for _, svc := range current.Services {
		if svc.Type != "api" || len(svc.raw) == 0 {
			continue
		}
		data, err := json.Marshal(map[string][]json.RawMessage{"services": {svc.raw}})
		if err != nil {
			return err
		}
		return writeProfileFile(ctx, filepath.Join(stage, "sbm-api.json"), data, gid)
	}
	return errors.New(i18n.T("profile.api.unreadable"))
}

func replaceActive(link, target string) error {
	dir, err := os.MkdirTemp(filepath.Dir(link), ".switch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	temp := filepath.Join(dir, "active")
	if err = os.Symlink(target, temp); err != nil {
		return err
	}
	return os.Rename(temp, link)
}

func (e Environment) switchProfile(ctx context.Context, p Plan, dest string, c ProfileChange) error {
	account, err := e.profileAccount(ctx, p)
	if err != nil {
		return err
	}
	e.stage(i18n.T("profile.validating"))
	if err = e.checkProfile(ctx, p, dest, account); err != nil {
		return fmt.Errorf(i18n.T("profile.target.invalid"), c.Previous, err)
	}
	previous := c.Request
	if c.PreviousProxy != "" {
		previous.Proxy = c.PreviousProxy
	}
	if p.Running {
		if c.Proxy == "" || c.URL == "" {
			return errors.New(i18n.T("profile.target.proxy.required"))
		}
		if err = e.verify(ctx, p, previous, true); err != nil {
			return fmt.Errorf(i18n.T("profile.before.failed"), c.Previous, err)
		}
	}
	old, err := os.Readlink(p.Active)
	if err != nil {
		return err
	}
	op := operation{Plan: p, PreviousTarget: old, NextTarget: dest}
	if err = e.writeOperation(op); err != nil {
		return err
	}
	if err = replaceActive(p.Active, dest); err != nil {
		return errors.Join(err, os.Remove(e.journal()))
	}
	if p.Running {
		e.stage(i18n.T("profile.restarting"))
		if _, err = e.ctl(ctx, "restart", p.Unit); err == nil {
			e.stage(i18n.T("profile.verifying"))
			if err = e.verifyUntil(ctx, p, c.Request, true, time.Now().Add(45*time.Second)); err != nil {
				err = fmt.Errorf(i18n.T("profile.target.failed"), err)
			}
		} else {
			err = fmt.Errorf(i18n.T("profile.restart.failed"), err)
		}
	}
	if err == nil {
		return os.Remove(e.journal())
	}
	recovery, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	e.stage(i18n.T("profile.restoring"))
	if restore := e.restoreProfile(recovery, op, previous); restore != nil {
		return fmt.Errorf(i18n.T("profile.rollback.failed"), err, restore)
	}
	return fmt.Errorf(i18n.T("profile.rollback.ok"), c.Previous, err)
}

func (e Environment) restoreProfile(ctx context.Context, op operation, r Request) error {
	p := op.Plan
	link, err := os.Readlink(p.Active)
	if err != nil {
		return err
	}
	if link != op.NextTarget && link != op.PreviousTarget {
		return errors.New(i18n.T("recovery.active.drift"))
	}
	if link != op.PreviousTarget {
		if err = replaceActive(p.Active, op.PreviousTarget); err != nil {
			return err
		}
	}
	if p.Running {
		if _, err = e.ctl(ctx, "restart", p.Unit); err != nil {
			return err
		}
		if err = e.verify(ctx, p, r, true); err != nil {
			return err
		}
	}
	return os.Remove(e.journal())
}
