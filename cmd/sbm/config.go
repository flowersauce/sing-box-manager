//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/erikgeiser/promptkit"
	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
)

type profileCommand struct {
	args, effect, example string
}

const probeFlags = "[--proxy URL] [--check] [--url HTTPS_URL] [--yes]"

var profileCommands = map[string]profileCommand{
	"list":   {"", "profile.list.help", "list --json"},
	"import": {"[FILE | URL | --remote] [--name NAME]", "profile.import.help", "import ./home.json --name home"},
	"edit":   {"[NAME] [--name NAME] [--source FILE_OR_URL]", "profile.edit.help", "edit home --name work"},
	"update": {"[NAME] " + probeFlags, "profile.update.help", "update work"},
	"select": {"[NAME] " + probeFlags, "profile.select.help", "select home"},
	"remove": {"NAME", "profile.remove.help", "remove work"},
}

func profileHelp(action string) string {
	if action == "" {
		var lines []string
		for _, name := range []string{"list", "import", "edit", "update", "select", "remove"} {
			lines = append(lines, strings.TrimSpace("sbm profile "+name+" "+profileCommands[name].args))
		}
		return i18n.T("help.usage") + strings.Join(lines, "\n      ") + i18n.T("help.profile.examples")
	}
	c := profileCommands[action]
	usage := strings.TrimSpace("sbm profile " + action + " " + c.args)
	detail := i18n.T(c.effect)
	if action == "select" || action == "update" {
		detail += i18n.T("help.profile.check")
	}
	return i18n.T("help.usage") + usage + " [--json] [--no-input]\n" + detail + i18n.T("help.example") + c.example
}

type configOptions struct {
	name, source, proxy, url string
	yes, check               bool
	remote                   bool
}

func (o *configOptions) flags(f *flag.FlagSet, action string) {
	switch action {
	case "edit":
		f.StringVar(&o.name, "name", "", i18n.T("profile.new.name"))
		f.StringVar(&o.source, "source", "", i18n.T("profile.new.source"))
	case "import":
		f.StringVar(&o.name, "name", "", i18n.T("profile.name"))
		f.BoolVar(&o.remote, "remote", false, i18n.T("profile.remote.flag"))
	case "select", "update":
		f.StringVar(&o.proxy, "proxy", "", i18n.T("proxy.new"))
		f.BoolVar(&o.check, "check", false, i18n.T("profile.check.flag"))
		f.StringVar(&o.url, "url", "", i18n.T("proxy.test.url"))
		f.BoolVar(&o.yes, "yes", false, i18n.T("profile.confirm.select"))
	}
}

func validateProfileProbe(c unitsetup.ProfileChange) error {
	if err := validateProxy(c.Proxy); err != nil {
		return err
	}

	if c.URL != "" {
		u, err := url.Parse(c.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			return errors.New(i18n.T("proxy.https"))
		}
	}
	return nil
}

func applyProfileInput(ctx context.Context) error {
	if os.Geteuid() != 0 {
		return errors.New(i18n.T("auth.required"))
	}
	var c unitsetup.ProfileChange
	if err := json.NewDecoder(os.Stdin).Decode(&c); err != nil {
		return err
	}
	if err := validateProfileProbe(c); err != nil {
		return err
	}
	return runProfileChange(ctx, unitsetup.System(), c)
}

func (o configOptions) run(ctx context.Context, store manager.Store, opt options, action, arg string) error {
	b, err := store.Binding()
	if err != nil {
		return err
	}
	if b == nil {
		return errors.New(i18n.T("init.required"))
	}
	env := unitsetup.System()
	r := unitsetup.Request{Unit: b.Unit, Proxy: o.proxy, URL: o.url}
	p, err := env.Inspect(ctx, unitsetup.Request{Unit: r.Unit})
	if err != nil {
		return err
	}
	if p.Installed && !p.ProfilesReady {
		return errors.New(i18n.T("init.incomplete"))
	}
	profiles, err := env.Profiles(p)
	if err != nil {
		return err
	}
	if action == "list" {
		if opt.json {
			return json.NewEncoder(os.Stdout).Encode(profiles)
		}
		for _, item := range profiles {
			mark := " "
			if item.Active {
				mark = opt.out.color("✓", green)
			}
			fmt.Fprintln(opt.out, mark, item.Name)
		}
		return nil
	}

	c := unitsetup.ProfileChange{Action: action, PlanID: p.ID(), Request: r}
	var names []string
	for _, item := range profiles {
		names = append(names, item.Name)
		if item.Active {
			c.Previous = item.Name
		}
	}
	if action == "import" {
		c.Name, c.Config, err = o.importSource(ctx, opt, arg, names)
		c.Source = o.source
		if err != nil {
			return err
		}
	} else {
		c.Name = arg
		if c.Name == "" {
			if action == "remove" {
				return errors.New(i18n.T("profile.name.required"))
			}
			if !opt.interactive() {
				return errors.New(i18n.T("profile.name.required"))
			}
			question := i18n.T("profile.choose")
			prompt := opt.prompt.selectPrompt(question, names)
			prompt.ExtendedTemplateFuncs["note"] = func(name string) string {
				if name == c.Previous {
					return opt.prompt.muted(i18n.T("profile.current.marker"))
				}
				return ""
			}
			c.Name, err = prompt.RunPrompt()
			if err != nil {
				return err
			}
			fmt.Fprintln(opt.prompt, opt.prompt.completed(question, c.Name))
		}
	}
	if action != "import" && !slices.Contains(names, c.Name) {
		return fmt.Errorf(i18n.T("profile.missing"), c.Name)
	}
	result := unitsetup.Profile{Name: c.Name, Active: action == "select"}
	label := i18n.T("profile.imported")
	if action == "edit" {
		for _, v := range profiles {
			if v.Name == c.Name {
				c.NewName, c.Source, c.PreviousSource = v.Name, v.Source, v.Source
			}
		}
		if o.name == "" && o.source == "" {
			if !opt.interactive() {
				return errors.New(i18n.T("profile.edit.required"))
			}
			c.NewName, err = opt.prompt.profileName(c.NewName, c.Name, names)
			if err != nil {
				return err
			}
			c.Source, err = promptProfileSource(opt, c.Source)
			if err != nil {
				return err
			}
		} else {
			if o.name != "" {
				c.NewName = o.name
			}
			if o.source != "" {
				c.Source, err = profileSourceValue(o.source, c.PreviousSource, strings.Contains(o.source, "://"))
				if err != nil {
					return err
				}
			}
		}
		if err := unitsetup.ValidateProfileName(c.NewName); err != nil {
			return err
		}
		result.Name = c.NewName
		label = i18n.T("profile.saved")
	}
	if action == "remove" {
		if c.Name == c.Previous {
			return errors.New(i18n.T("profile.remove.active"))
		}
		label = i18n.T("profile.removed")
	}
	if action == "select" {
		label = i18n.T("profile.switched")
	}
	unchanged := false
	if action == "update" {
		for _, profile := range profiles {
			if profile.Name != c.Name {
				continue
			}
			if profile.Source == "" {
				return errors.New(i18n.T("profile.source.missing"))
			}
			old, err := profile.Content()
			if err != nil {
				return err
			}
			c.ExpectedHash = unitsetup.ContentHash(old)
			source := configOptions{name: c.Name}
			_, c.Config, err = source.importSource(ctx, opt, profile.Source, nil)
			if err != nil {
				return err
			}
			c.Source = profile.Source
			c.PreviousSource = profile.Source
			unchanged = bytes.Equal(old, c.Config)
			result.Active = profile.Active
		}
		label = i18n.T("profile.refreshed")
	}
	check := o.check || o.proxy != "" || o.url != ""
	if check {
		if !p.Running || !result.Active {
			return errors.New(i18n.T("profile.check.inactive"))
		}
		if c.URL == "" {
			c.URL = "https://example.com/"
		}
		if err := validateProfileProbe(c); err != nil {
			return err
		}
	}
	if unchanged {
		label = i18n.T("profile.up.to.date")
	} else if action == "select" && c.Previous == c.Name {
		label = i18n.T("profile.already.active")
	} else {
		if (action == "select" || action == "update" && result.Active) && p.Running {
			if !o.yes {
				if !opt.interactive() {
					return errors.New(i18n.T("profile.restart.consent"))
				}
				prompt := opt.prompt.profileRestartPrompt(action, c.Previous, c.Name)
				answer, err := prompt.RunPrompt()
				if err != nil {
					return err
				}
				if answer == "prompt.cancel" {
					return promptkit.ErrAborted
				}
			}
		}
		if err = validateProfileProbe(c); err != nil {
			return err
		}
		err = applyProfileChange(ctx, env, c, opt.interactive())
		if err != nil {
			return err
		}
	}
	if check {
		proxy := c.Proxy
		if proxy == "" {
			proxy, err = probeAddress(ctx, env, p, c.Name, i18n.T("proxy.target"), "--proxy", opt)
		}
		if err == nil {
			_, err = env.Run(ctx, "curl", "--disable", "--noproxy", "", "--proxy", proxy, "--max-time", "5", "--fail", "--silent", "--show-error", "--output", "/dev/null", c.URL)
		}
		if err != nil {
			return fmt.Errorf(i18n.T("profile.check.failed"), c.Name, err)
		}
	}
	if opt.json {
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	detail := result.Name
	if action == "select" && c.Previous != c.Name {
		label = i18n.T("profile.active")
		detail = c.Previous + " → " + c.Name
		if !p.Running {
			detail += i18n.T("profile.next.start")
		}
	}
	fmt.Fprintln(opt.out, opt.out.completed(label, detail))
	return nil
}

func applyProfileChange(ctx context.Context, env unitsetup.Environment, c unitsetup.ProfileChange, interactive bool) error {
	c.ShowProgress = interactive
	if os.Geteuid() == 0 {
		return runProfileChange(ctx, env, c)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	args := []string{"--", exe, "__language", i18n.Active(), "__apply-profile"}
	if !interactive {
		args = append([]string{"-n"}, args...)
	}
	cmd := exec.Command("sudo", args...)
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	return cmd.Run()
}

func runProfileChange(ctx context.Context, env unitsetup.Environment, c unitsetup.ProfileChange) error {
	if c.ShowProgress {
		var clear func()
		env.OnStage = func(message string) {
			if clear != nil {
				clear()
			}
			clear = showProgress(message)
		}
		defer func() {
			if clear != nil {
				clear()
			}
		}()
	}
	return env.ChangeProfile(ctx, c)
}
