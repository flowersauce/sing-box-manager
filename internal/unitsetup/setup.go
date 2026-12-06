//go:build linux

// Package unitsetup manages a single system-wide sing-box configuration entry.
package unitsetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

// Upstream SagerNet/sing-box v1.14.5 release/config/sing-box.service.
//
//go:embed template.service
var template string

type Request struct {
	RollbackProxy                 string
	Unit                          string
	Create, Undo, Start, Enable   bool
	AutoCreate                    bool
	ConfigDir, Binary, Proxy, URL string
}
type Plan struct {
	ProfileRecovery                                         bool   `json:",omitempty"`
	ProfilesReady                                           bool   `json:",omitempty"`
	PendingProfile                                          string `json:",omitempty"`
	APIURL, APIFile                                         string `json:",omitempty"`
	Unit, File, Active, Source, Original, Command, Baseline string
	Create, Running, Enable, Undo, Installed, Recovery      bool
}

func (p Plan) ID() string { b, _ := json.Marshal(p); return fmt.Sprintf("%x", sha256.Sum256(b)) }

type Environment struct {
	OnStage  func(string)
	OnGroups func(int)
	api      apiBackend
	Root     string
	Run      func(context.Context, string, ...string) (string, error)
}

func System() Environment {
	return Environment{api: systemAPI(), Root: "/", Run: func(ctx context.Context, name string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		var diag bytes.Buffer
		cmd.Stderr = &diag
		b, err := cmd.Output()
		if err != nil {
			return string(b), fmt.Errorf("%s: %w %s", name, err, strings.TrimSpace(diag.String()))
		}
		return string(b), nil
	}}
}
func (e Environment) base() string { return filepath.Join(e.Root, "etc/sbm") }
func (e Environment) ctl(ctx context.Context, args ...string) (string, error) {
	return e.Run(ctx, "systemctl", append([]string{"--system", "--no-pager", "--no-ask-password"}, args...)...)
}
func (e Environment) receipt() (Plan, error) {
	var p Plan
	b, err := os.ReadFile(filepath.Join(e.base(), "systemd.json"))
	if err == nil {
		err = json.Unmarshal(b, &p)
	}
	return p, err
}

var simplePath = regexp.MustCompile(`^/[a-zA-Z0-9_./+-]+$`)
var direct = regexp.MustCompile(`^ExecStart=(/[^ ]*/sing-box) -D (/[^ ]+) -C (/[^ ]+) run$`)

func (e Environment) Inspect(ctx context.Context, r Request) (Plan, error) {
	p := Plan{Unit: r.Unit, Create: r.Create, Enable: r.Enable, Active: filepath.Join(e.base(), "active")}
	op, pendingErr := e.pending()
	if pendingErr == nil {
		if !r.Undo || op.Plan.Unit != r.Unit {
			return p, fmt.Errorf(i18n.T("setup.pending"), op.Plan.Unit)
		}
		p = op.Plan
		p.Recovery = true
		p.ProfileRecovery = op.NextTarget != "" || op.UpdateBackup != ""
		return p, nil
	}
	if !errors.Is(pendingErr, os.ErrNotExist) {
		return p, pendingErr
	}
	old, err := e.receipt()
	installed := err == nil
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return p, err
	}
	if installed && old.Unit != r.Unit {
		return p, fmt.Errorf(i18n.T("setup.active.owned"), old.Unit)
	}
	if r.Undo && !installed {
		return p, errors.New(i18n.T("setup.undo.missing"))
	}
	dir := filepath.Join(e.Root, "etc/systemd/system")
	p.File = filepath.Join(dir, r.Unit+".d", "90-sbm.conf")
	if installed {
		p = old
	}
	out, err := e.ctl(ctx, "show", "--property=Id,LoadState,ActiveState,NeedDaemonReload,ExecStart,ExecStartPre,ExecStartPost,ExecCondition,SubState,DropInPaths,FragmentPath", "--", r.Unit)
	props := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, "=")
		props[k] = v
	}
	missing := props["LoadState"] == "not-found"
	if err != nil && !missing {
		return p, fmt.Errorf(i18n.T("setup.unit.read"), r.Unit, err)
	}
	if (!missing && props["LoadState"] != "loaded") || (!missing && props["Id"] != r.Unit) {
		return p, errors.New(i18n.T("setup.unit.alias"))
	}
	if r.Create && installed && !old.Create {
		return p, errors.New(i18n.T("setup.create.existing"))
	}
	if !installed && missing && r.AutoCreate && !r.Undo && r.Unit == "sing-box.service" {
		p.Create = true
	}
	if p.Create {
		p.File = filepath.Join(dir, r.Unit)
	}
	if !installed && missing != p.Create {
		return p, errors.New(i18n.T("setup.target.missing"))
	}
	if installed && missing {
		return p, errors.New(i18n.T("setup.unit.gone"))
	}
	if props["NeedDaemonReload"] == "yes" {
		return p, errors.New(i18n.T("setup.unit.reload"))
	}
	state := props["ActiveState"]
	if !missing && state != "inactive" && state != "active" {
		return p, fmt.Errorf(i18n.T("setup.state.invalid"), state)
	}
	if state == "active" && props["SubState"] != "running" {
		return p, fmt.Errorf(i18n.T("setup.substate.invalid"), props["SubState"])
	}
	p.Running = state == "active" || (missing && r.Start)
	p.Undo = r.Undo
	p.Installed = installed
	if installed {
		b, err := os.ReadFile(p.File)
		if err != nil {
			return p, err
		}
		if string(b) != p.content() {
			return p, errors.New(i18n.T("setup.unit.modified"))
		}
		if _, err = os.Readlink(p.Active); err != nil {
			return p, err
		}
		if !r.Undo {
			if info, x := os.Stat(p.Active); x != nil || !info.IsDir() {
				return p, errors.New(i18n.T("setup.active.unavailable"))
			}
		}
		if !strings.Contains(props["ExecStart"], "argv[]="+p.Command+" ;") {
			return p, errors.New(i18n.T("setup.command.drift"))
		}
	}
	if !installed {
		for _, path := range []string{p.File, p.Active} {
			if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
				return p, fmt.Errorf(i18n.T("setup.path.exists"), path)
			}
		}
	}
	binary, work := r.Binary, "/var/lib/sing-box"
	if p.Create {
		if !installed {
			if !simplePath.MatchString(r.Binary) || filepath.Base(r.Binary) != "sing-box" || !simplePath.MatchString(r.ConfigDir) {
				return p, errors.New(i18n.T("setup.paths.required"))
			}
			if r.AutoCreate {
				if _, err := exec.LookPath(filepath.Join(e.Root, r.Binary)); err != nil {
					return p, fmt.Errorf(i18n.T("setup.core.invalid"), err)
				}
				if _, err := e.Run(ctx, "id", "-u", "--", "sing-box"); err != nil {
					return p, fmt.Errorf(i18n.T("setup.account.required"), err)
				}
				files, err := filepath.Glob(filepath.Join(r.ConfigDir, "*.json"))
				if err != nil || len(files) == 0 {
					return p, fmt.Errorf(i18n.T("setup.source.unreadable"), r.ConfigDir)
				}
			}
			p.Source = r.ConfigDir
		}
		if props["DropInPaths"] != "" {
			return p, errors.New(i18n.T("setup.unit.extra"))
		}
		if !missing && props["FragmentPath"] != p.File {
			return p, errors.New(i18n.T("setup.unit.overridden"))
		}
	} else {
		if props["ExecStartPre"] != "" || props["ExecStartPost"] != "" || props["ExecCondition"] != "" {
			return p, errors.New(i18n.T("setup.hooks"))
		}
		data, err := os.ReadFile(props["FragmentPath"])
		if err != nil {
			return p, err
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		if installed && sum != p.Baseline && !r.Undo {
			return p, errors.New(i18n.T("setup.original.changed"))
		}
		if installed {
			if props["DropInPaths"] != p.File {
				return p, errors.New(i18n.T("setup.overrides.extra"))
			}
		} else {
			if props["DropInPaths"] != "" {
				return p, errors.New(i18n.T("setup.direct.only"))
			}
			var match []string
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "ExecStart=") {
					if match != nil {
						return p, errors.New(i18n.T("setup.exec.multiple"))
					}
					match = direct.FindStringSubmatch(line)
					if match == nil {
						return p, errors.New(i18n.T("setup.exec.unsupported"))
					}
				}
			}
			if match == nil {
				return p, errors.New(i18n.T("setup.exec.missing"))
			}
			for _, path := range match[1:] {
				if !simplePath.MatchString(path) {
					return p, errors.New(i18n.T("setup.exec.special"))
				}
			}
			p.Original = strings.TrimPrefix(match[0], "ExecStart=")
			if !strings.Contains(props["ExecStart"], "argv[]="+p.Original+" ;") {
				return p, errors.New(i18n.T("setup.exec.mismatch"))
			}
			p.Source = match[3]
			p.Baseline = sum
			binary, work = match[1], match[2]
		}
	}
	if !installed {
		p.Command = binary + " -D " + work + " -C " + p.Active + " run"
	}
	if r.AutoCreate && !p.Create && (r.Binary != "/usr/bin/sing-box" && !strings.HasPrefix(p.Command, r.Binary+" ") || r.ConfigDir != "/etc/sing-box" && r.ConfigDir != p.Source) {
		return p, errors.New(i18n.T("setup.create.flags"))
	}
	if !p.Undo {
		if err = e.planAPI(ctx, &p); err != nil {
			return p, err
		}
	}
	return p, nil
}
func (p Plan) content() string {
	if p.Create {
		return strings.Replace(template, "/usr/bin/sing-box -D /var/lib/sing-box -C /etc/sing-box run", p.Command, 1)
	}
	return "[Service]\nExecStart=\nExecStart=" + p.Command + "\n"
}

// VerifyInstalled checks the inspected service without applying a system change.
func (e Environment) VerifyInstalled(ctx context.Context, p Plan, r Request) error {
	if !p.Installed || p.Undo || p.Recovery {
		return errors.New(i18n.T("setup.preview.required"))
	}
	return e.verify(ctx, p, r, true)
}

func (e Environment) verify(ctx context.Context, p Plan, r Request, managed bool) error {
	return e.verifyUntil(ctx, p, r, managed, time.Time{})
}
func (e Environment) verifyUntil(ctx context.Context, p Plan, r Request, managed bool, startupDeadline time.Time) error {
	if !p.Running {
		return nil
	}
	var err error
	for i := 1; ; i++ {
		waitingForListener := false
		_, err = e.ctl(ctx, "is-active", "--quiet", p.Unit)
		if err == nil && r.Proxy != "" {
			_, err = e.Run(ctx, "curl", "--disable", "--noproxy", "", "--proxy", r.Proxy, "--max-time", "3", "--fail", "--silent", "--show-error", "--output", "/dev/null", r.URL)
			var exit *exec.ExitError
			waitingForListener = errors.As(err, &exit) && exit.ExitCode() == 7
		}
		if err == nil {
			err = e.checkAPI(ctx, p, managed)
		}
		if err == nil {
			return nil
		}
		waitingForStartup := (waitingForListener || r.Proxy == "") && time.Now().Before(startupDeadline)
		if i >= 6 && !waitingForStartup {
			if waitingForListener {
				return fmt.Errorf(i18n.T("proxy.not.ready"), err)
			}
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

const (
	ManagementDrift  = "needs_review"
	ManagementActive = "managed"
)

// ManagedEntry reports drift even when the previously installed command is still loaded.
func (e Environment) ManagedEntry(ctx context.Context, unit string) (Plan, string, error) {
	p, err := e.receipt()
	if errors.Is(err, os.ErrNotExist) || err == nil && p.Unit != unit {
		return Plan{}, "", nil
	}
	if err != nil {
		return Plan{}, "", err
	}
	p, err = e.Inspect(ctx, Request{Unit: unit})
	if err != nil {
		return Plan{}, "", err
	}
	profiles, err := e.Profiles(p)
	if err != nil {
		return Plan{}, "", err
	}
	for _, profile := range profiles {
		if profile.Active {
			return p, profile.Name, nil
		}
	}
	return p, "", nil
}

func (e Environment) stage(message string) {
	if e.OnStage != nil {
		e.OnStage(message)
	}
}
