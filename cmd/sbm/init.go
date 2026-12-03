package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/erikgeiser/promptkit"
	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
)

const initHelp = "init.help"

type initOptions struct {
	unitsetup.Request

	preview, yes bool
	approved     string
}

func (s *initOptions) flags(f *flag.FlagSet) {
	f.StringVar(&s.Unit, "service", "sing-box.service", i18n.T("init.service"))
	f.StringVar(&s.Binary, "bin", "/usr/bin/sing-box", i18n.T("init.bin"))
	f.StringVar(&s.ConfigDir, "config-dir", "/etc/sing-box", i18n.T("init.source"))
	f.BoolVar(&s.Undo, "undo", false, i18n.T("init.undo"))
	f.StringVar(&s.Proxy, "proxy", "", i18n.T("init.proxy"))
	f.StringVar(&s.URL, "url", "https://example.com/", i18n.T("proxy.test.url"))
	f.BoolVar(&s.preview, "preview", false, i18n.T("init.preview"))
	f.BoolVar(&s.yes, "yes", false, i18n.T("init.yes"))
	f.StringVar(&s.approved, "approved-plan", "", i18n.T("init.approved"))
}
func (s initOptions) run(ctx context.Context, store manager.Store, opt options) error {
	if runtime.GOOS != "linux" {
		return errors.New(i18n.T("init.linux.only"))
	}
	if s.Unit != "sing-box.service" && !s.Undo {
		return errors.New(i18n.T("init.unit.only"))
	}
	env := unitsetup.System()
	s.AutoCreate = !s.Undo
	animate := opt.interactive() && !s.preview && !s.yes && !s.Undo && s.approved == "" && s.Proxy == ""
	if _, err := manager.Service(s.Unit, "system"); err != nil {
		return err
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New(i18n.T("proxy.https"))
	}
	if err := validateProxy(s.Proxy); err != nil {
		return err
	}
	groups := -1
	env.OnGroups = func(n int) { groups = n }
	reportGroups := func() {
		if groups >= 0 {
			fmt.Fprintln(os.Stderr, i18n.T("api.label"), groupStatus(groups))
		}
	}
	if s.approved != "" {
		if os.Geteuid() != 0 {
			return errors.New(i18n.T("auth.required"))
		}
		err = env.Apply(ctx, s.Request, s.approved)
		if err == nil && !s.Undo {
			reportGroups()
		}
		return err
	}
	var p unitsetup.Plan
	if animate {
		bound, err := store.Binding()
		if err != nil {
			return err
		}
		same := bound != nil && bound.Kind == "systemd" && bound.Scope == "system" && bound.Unit == s.Unit
		result, x := inspectWithLogo(ctx, opt.prompt, env, s.Request, same)
		if x != nil || result.result != "" {
			return x
		}
		p = result.plan
	} else {
		p, err = env.Inspect(ctx, s.Request)
	}
	if err != nil {
		return err
	}
	ensureProfile := func() error {
		current, err := env.Inspect(ctx, unitsetup.Request{Unit: p.Unit})
		if err != nil {
			return err
		}
		if current.ProfilesReady {
			return nil
		}
		fmt.Fprintln(os.Stderr, i18n.T("init.snapshot"))
		return applyProfileChange(ctx, env, unitsetup.ProfileChange{Action: "snapshot", Name: unitsetup.OriginalProfile, PlanID: current.ID(), Request: unitsetup.Request{Unit: p.Unit}}, opt.interactive())
	}
	if p.Installed && !p.Undo && !p.Recovery && !s.preview {
		bound, err := store.Binding()
		if err != nil {
			return err
		}
		if err := env.VerifyInstalled(ctx, p, s.Request); err != nil {
			return err
		}
		if !p.ProfilesReady {
			return errors.New(i18n.T("init.incomplete"))
		}
		if bound == nil || bound.Kind != "systemd" || bound.Scope != "system" || bound.Unit != p.Unit {
			target, _ := manager.Service(p.Unit, "system")
			if err := store.Bind(ctx, target); err != nil {
				return err
			}
		}
		if opt.json {
			return json.NewEncoder(os.Stdout).Encode(p)
		}
		result, detail := i18n.T("init.stopped"), p.Unit
		if p.Running {
			result = i18n.T("init.verified")
			if s.Proxy != "" {
				result = i18n.T("init.proxy.verified")
			}
			detail = fmt.Sprintf(i18n.T("init.group.count"), p.Unit, groups)
		}
		fmt.Fprintln(opt.out, opt.out.completed(result, detail))
		return nil
	}
	verified, err := env.PreviewAPI(ctx, p)
	if err != nil {
		return err
	}
	if s.preview && opt.json {
		return json.NewEncoder(os.Stdout).Encode(p)
	}
	action := i18n.T("init.modify")
	if p.Create {
		action = i18n.T("init.create")
	}
	if p.Installed {
		action = i18n.T("init.verify")
	}
	if p.Undo {
		action = i18n.T("init.undo")
	}
	if p.Recovery {
		action = i18n.T("init.recover")
	}
	fmt.Fprintf(os.Stderr, "%s  %s\n", action, p.Unit)
	switch {
	case p.Recovery:
		fmt.Fprintln(os.Stderr, i18n.T("init.recovery.notice"))
	case p.Undo && p.Create:
		fmt.Fprintln(os.Stderr, i18n.T("init.remove.notice"))
	case p.Undo:
		fmt.Fprintln(os.Stderr, i18n.T("init.restore.notice"))
	case !p.Installed:
		fmt.Fprintln(os.Stderr, i18n.T("init.import.notice"))
	}
	if p.Running && (!p.Installed || p.Undo || p.Recovery) {
		fmt.Fprintln(os.Stderr, i18n.T("init.interrupt"))
	} else if !p.Running && !p.Recovery && !(p.Undo && p.Create) {
		fmt.Fprintln(os.Stderr, i18n.T("init.stays.stopped"))
	}
	if p.Create && !p.Installed && !p.Recovery {
		fmt.Fprintln(os.Stderr, i18n.T("init.autostart.off"))
	}
	fmt.Fprintf(os.Stderr, i18n.T("init.paths"), p.File, p.Source)
	if p.Original != "" {
		fmt.Fprintln(os.Stderr, i18n.T("init.old.command"), p.Original)
	}
	fmt.Fprintln(os.Stderr, i18n.T("init.new.command"), p.Command)
	if !p.Undo && !p.Recovery {
		if p.APIFile != "" && !p.Installed {
			fmt.Fprintf(os.Stderr, i18n.T("init.api.create"), p.APIURL)
		} else {
			if verified {
				fmt.Fprintf(os.Stderr, i18n.T("init.api.connected"), p.APIURL)
			} else {
				fmt.Fprintf(os.Stderr, i18n.T("init.api.verify"), p.APIURL)
			}
		}
	}
	if !p.Undo && !p.Recovery {
		fmt.Fprintf(os.Stderr, i18n.T("init.user.binding"), p.Unit)
	}
	if s.preview {
		return nil
	}
	groups = -1 // Report only verification of the applied state.
	if p.Running && !(p.Undo && p.Create && !p.Recovery) && s.Proxy == "" {
		if p.Undo || p.Recovery {
			// The running entry can differ from the entry being restored.
			if !opt.interactive() {
				return errors.New(i18n.T("init.undo.proxy.required"))
			}
			s.Proxy, err = opt.prompt.proxyPrompt(i18n.T("init.undo.proxy")).RunPrompt()
		} else {
			profile := unitsetup.OriginalProfile
			if p.Installed {
				profile = ""
			}
			s.Proxy, err = probeAddress(ctx, env, p, profile, i18n.T("proxy.local"), "--proxy", opt)
		}
		if err != nil {
			return err
		}
		if s.Proxy == "" {
			return errors.New(i18n.T("proxy.required"))
		}
		if err = validateProxy(s.Proxy); err != nil {
			return err
		}
	}

	if !s.yes {
		if !opt.interactive() {
			return errors.New(i18n.T("init.script.yes"))
		}
		question := i18n.T("init.confirm")
		if !p.Undo && !p.Recovery {
			if p.Create {
				question = fmt.Sprintf(i18n.T("init.create.prompt"), p.Unit)
			} else {
				question = fmt.Sprintf(i18n.T("init.adjust.prompt"), p.Unit)
			}
		}
		answer, err := opt.prompt.choicePrompt(question, []string{"prompt.cancel", "prompt.apply"}, i18n.T).RunPrompt()
		if err != nil {
			return err
		}
		if answer != "prompt.apply" {
			if !p.Undo && !p.Recovery {
				fmt.Fprintln(opt.prompt, i18n.T("init.declined"))
			}
			return promptkit.ErrAborted
		}
	}
	if os.Geteuid() == 0 {
		err = env.Apply(ctx, s.Request, p.ID())
	} else {
		exe, x := os.Executable()
		if x != nil {
			return x
		}
		args := []string{"--", exe, "__language", i18n.Active(), "init", "--approved-plan", p.ID(), "--service", s.Unit, "--url", s.URL, "--proxy", s.Proxy}
		args = append(args, "--bin", s.Binary, "--config-dir", s.ConfigDir)
		if s.Undo {
			args = append(args, "--undo")
		}
		if opt.noInput || !opt.interactive() {
			args = append([]string{"-n"}, args...)
		}
		cmd := exec.Command("sudo", args...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stderr
		cmd.Stderr = os.Stderr
		err = cmd.Run()
	}
	if err != nil {
		return err
	}
	if !p.Undo && !p.Recovery {
		if err := ensureProfile(); err != nil {
			return fmt.Errorf(i18n.T("init.snapshot.failed"), err)
		}
		reportGroups()
		b, _ := manager.Service(p.Unit, "system")
		if err = store.Bind(ctx, b); err != nil {
			return fmt.Errorf(i18n.T("init.bind.failed"), err, p.Unit)
		}
	}
	if p.Undo && !p.Recovery {
		if err = store.ForgetService(ctx, p.Unit); err != nil {
			return fmt.Errorf(i18n.T("init.unbind.failed"), err)
		}
	}
	if opt.json {
		return json.NewEncoder(os.Stdout).Encode(p)
	}
	result := i18n.T("init.stopped")
	if p.Running {
		result = i18n.T("init.proxy.verified")
	}
	if p.Undo {
		result = i18n.T("init.undone")
	}
	if p.Recovery {
		result = i18n.T("init.restored")
	}
	fmt.Fprintln(opt.out, opt.out.completed(result, p.Unit))
	if !p.Undo && !p.Recovery {
		if target, err := os.Readlink(p.Active); err == nil {
			fmt.Fprintln(opt.out, opt.out.completed(i18n.T("profile.active"), filepath.Base(target)))
		}
		if !p.Running {
			fmt.Fprintln(opt.out, i18n.T("init.start.hint"))
		}
	}
	return nil
}

func validateProxy(proxy string) error {
	if proxy == "" {
		return nil
	}
	u, err := url.Parse(proxy)
	if err != nil || u.Host == "" || (u.Scheme != "socks5h" && u.Scheme != "http" && u.Scheme != "socks5") {
		return errors.New(i18n.T("proxy.scheme"))
	}
	if u.Hostname() != "localhost" && !net.ParseIP(u.Hostname()).IsLoopback() {
		return errors.New(i18n.T("proxy.loopback"))
	}
	return nil
}

func groupStatus(n int) string { return localizedGroupStatus(i18n.Active(), n) }

func localizedGroupStatus(lang string, n int) string {
	if n == 0 {
		return i18n.Text(lang, "api.no.groups")
	}
	return fmt.Sprintf(i18n.Text(lang, "api.connected.groups"), n)
}
