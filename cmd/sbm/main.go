//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/erikgeiser/promptkit"
	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"golang.org/x/term"
)

var version = "dev"

const help = "root.help"

type options struct {
	json    bool
	noInput bool
	out     display
	prompt  display
}

func (o *options) flags(f *flag.FlagSet) {
	f.BoolVar(&o.json, "json", o.json, i18n.T("flag.json"))
	f.BoolVar(&o.noInput, "no-input", o.noInput, i18n.T("flag.no.input"))
}

func (o options) interactive() bool {
	return !o.noInput && !o.json && term.IsTerminal(int(os.Stdin.Fd())) &&
		term.IsTerminal(int(os.Stdout.Fd())) && term.IsTerminal(int(os.Stderr.Fd()))
}

func main() {
	os.Exit(entry(os.Args[1:]))
}

func entry(args []string) int {
	if len(args) > 0 && args[0] == "__complete" {
		complete(args[1:])
		return 0
	}
	_ = i18n.Set("auto")
	// A privileged helper receives only the resolved catalog ID from the
	// caller. It never needs access to the caller's settings directory.
	if len(args) >= 3 && args[0] == "__language" {
		if err := i18n.Set(args[1]); err != nil {
			fmt.Fprintln(os.Stderr, "sbm:", err)
			return 1
		}
		args = args[2:]
	} else if len(args) == 0 || args[0] != "__package-remove" {
		if store, err := manager.UserStore(); err == nil {
			p, err := store.Preferences()
			if err == nil {
				err = i18n.Set(p.Language)
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "sbm:", fmt.Errorf(i18n.T("settings.read"), err))
			}
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	out := terminalDisplay(os.Stdout)
	prompt := terminalDisplay(os.Stderr)
	err := run(ctx, args, options{out: out, prompt: prompt})
	switch {
	case err == nil:
		return 0
	case errors.Is(err, promptkit.ErrAborted), errors.Is(err, context.Canceled):
		fmt.Fprintln(os.Stderr, prompt.muted(i18n.T("prompt.cancelled")))
		return 130
	default:
		fmt.Fprintln(os.Stderr, prompt.color("sbm:", red), err)
		return 1
	}
}

func run(ctx context.Context, args []string, opt options) error {
	if len(args) == 1 && args[0] == "__package-remove" {
		if os.Geteuid() != 0 {
			return errors.New(i18n.T("uninstall.auth"))
		}
		return unitsetup.System().RemovePackage(ctx)
	}
	if len(args) == 1 && args[0] == "__apply-profile" {
		return applyProfileInput(ctx)
	}
	root := flag.NewFlagSet("sbm", flag.ContinueOnError)
	root.SetOutput(io.Discard)
	opt.flags(root)
	watch := root.Bool("watch", false, i18n.T("watch.flag"))
	showVersion := root.Bool("version", false, i18n.T("flag.version"))
	if err := root.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Println(i18n.T(help))
			return nil
		}
		return err
	}
	if *showVersion {
		fmt.Println("sbm", version)
		return nil
	}
	args = root.Args()
	name := "status"
	defaultCommand := len(args) == 0
	if !defaultCommand {
		name, args = args[0], args[1:]
	}
	if name == "help" {
		if len(args) == 0 {
			fmt.Println(i18n.T(help))
			return nil
		}
		name, args = args[0], append(args[1:], "--help")
	}
	if *watch && !defaultCommand && name != "sing-box" {
		return errors.New(i18n.T("watch.invalid"))
	}
	if name == "settings" {
		return settingsCommand(args, opt)
	}
	if name == "sing-box" {
		if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
			fmt.Println(i18n.T("core.help"))
			return nil
		}
		name, args = args[0], args[1:]
		switch name {
		case "connection", "node", "status", "logs", "start", "stop", "autostart":
		default:
			return fmt.Errorf(i18n.T("core.unknown"), name)
		}
	} else if !defaultCommand && name != "init" && name != "profile" {
		return fmt.Errorf(i18n.T("root.unknown"), name)
	}
	var config configOptions
	var configAction, configArg string
	if name == "profile" {
		if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
			fmt.Println(profileHelp(""))
			return nil
		}
		configAction, args = args[0], args[1:]
		if _, ok := profileCommands[configAction]; !ok {
			return fmt.Errorf(i18n.T("profile.unknown"), configAction)
		}
		// Accept both "select NAME --proxy URL" and "select --proxy URL NAME".
		if configAction != "list" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
			configArg, args = args[0], args[1:]
		}
	}
	if name == "connection" {
		if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
			fmt.Println(i18n.T("connection.help"))
			return nil
		}
		if args[0] != "list" {
			return fmt.Errorf(i18n.T("cli.extra"), args[0], "sbm sing-box connection")
		}
		name, args = "connection list", args[1:]
	}
	if name == "node" {
		if len(args) > 0 && (args[0] == "list" || args[0] == "select" || args[0] == "test") {
			name = "node " + args[0]
			args = args[1:]
		} else if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
			fmt.Println(i18n.T("node.help") + selectUsage + "\n      " + testUsage)
			return nil
		} else {
			return fmt.Errorf(i18n.T("node.unknown"), args[0])
		}
	}
	f := flag.NewFlagSet(name, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	opt.flags(f)
	var setup initOptions
	var logs logOptions
	var group, node string
	var wait time.Duration
	switch name {
	case "init":
		setup.flags(f)
	case "profile":
		config.flags(f, configAction)
	case "logs":
		logs.flags(f)
	case "node select":
		f.StringVar(&group, "group", "", i18n.T("node.group"))
		f.StringVar(&node, "node", "", i18n.T("node.name"))
	case "node test":
		f.StringVar(&group, "group", "", i18n.T("node.group"))
		f.DurationVar(&wait, "wait", defaultLatencyWait, i18n.T("node.wait"))
	case "status", "connection list":
		f.BoolVar(watch, "watch", *watch, i18n.T("watch.flag"))
	case "autostart", "start", "stop", "node list":
	default:
		return fmt.Errorf(i18n.T("root.unknown"), name)
	}
	path := "sbm sing-box " + name
	if name == "profile" {
		path = "sbm profile " + configAction
	}
	if name == "init" {
		path = "sbm init"
	}
	var autostart string
	if name == "autostart" {
		for i, arg := range args {
			if arg == "on" || arg == "off" {
				autostart = arg
				args = append(args[:i:i], args[i+1:]...)
				break
			}
		}
	}
	if err := f.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			if name == "init" {
				fmt.Println(i18n.T(initHelp))
			} else if name == "profile" {
				fmt.Println(profileHelp(configAction))
			} else if name == "status" || name == "connection list" {
				fmt.Println(i18n.T("help.usage") + path + " [--watch] [--json] [--no-input]")
			} else if name == "autostart" {
				fmt.Println(i18n.T("autostart.help"))
			} else if name == "logs" {
				fmt.Println(i18n.T(logsHelp))
			} else if name == "node select" {
				fmt.Println(i18n.T("help.usage") + selectUsage + i18n.T("node.select.hint"))
			} else if name == "node test" {
				fmt.Printf(i18n.T("node.test.help"), testUsage, defaultLatencyWait)
			} else {
				fmt.Printf(i18n.T("core.action.help"), name)
			}
			return nil
		}
		return fmt.Errorf(i18n.T("cli.parse.failed"), err, path)
	}
	if name == "profile" && configAction != "list" && configArg == "" && f.NArg() == 1 {
		configArg = f.Arg(0)
	} else if f.NArg() != 0 {
		return fmt.Errorf(i18n.T("cli.extra"), f.Arg(0), path)
	}
	store, err := manager.UserStore()
	if err != nil {
		return err
	}
	if *watch && name != "connection list" && name != "status" {
		return errors.New(i18n.T("watch.invalid"))
	}
	if *watch || name == "connection list" {
		err := monitor(ctx, store, opt, name, *watch)
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	if name == "profile" {
		return config.run(ctx, store, opt, configAction, configArg)
	}
	if name == "logs" {
		return logs.run(ctx, store, opt.json)
	}
	if name == "node list" || name == "node select" || name == "node test" {
		if name == "node select" && !opt.interactive() && (group == "" || node == "") {
			return errors.New(i18n.T("node.select.args"))
		}
		if name == "node test" {
			if wait < 0 {
				return errors.New(i18n.T("node.wait.invalid"))
			}
			if !opt.interactive() && group == "" {
				return errors.New(i18n.T("node.test.args"))
			}
		}
		client, err := boundGroups(ctx, store)
		if err != nil {
			return err
		}
		if name == "node select" {
			return selectNode(ctx, client, opt, group, node)
		}
		if name == "node test" {
			return testNodes(ctx, client, opt, group, wait)
		}
		return listNodes(ctx, client, opt)
	}
	if name == "init" {
		return setup.run(ctx, store, opt)
	}
	if name == "autostart" {
		b, err := store.Binding()
		if err != nil {
			return err
		}
		if b == nil {
			return errors.New(i18n.T("autostart.binding"))
		}
		s, err := manager.Autostart(ctx, *b, autostart, opt.interactive())
		if err != nil {
			return err
		}
		if opt.json {
			return json.NewEncoder(os.Stdout).Encode(s)
		}
		fmt.Fprintln(opt.out, opt.out.completed(fmt.Sprintf(i18n.T("autostart.suffix"), b.Unit), autostartLabel(s.Autostart)))
		return nil
	}
	var s manager.Status
	if name == "status" {
		s, err = store.Status(ctx)
	} else {
		s, err = store.Change(ctx, name, opt.interactive())
	}
	// A read failure may still have a known binding. Keep the JSON useful
	// and report the original diagnostic on stderr with a failing exit code.
	if err != nil && name != "status" {
		return err
	}
	if s.Target != nil {
		env := unitsetup.System()
		p, profile, inspectErr := env.ManagedEntry(ctx, s.Target.Unit)
		switch {
		case inspectErr != nil:
			s.Management, s.ConfigEntry = unitsetup.ManagementDrift, inspectErr.Error()
		case p.Installed:
			s.Management, s.ConfigEntry, s.Profile = unitsetup.ManagementActive, p.Active, profile
		}
		if name == "status" && s.State == "running" {
			s.CurrentNodes = &manager.NodeSelection{}
			if p.Installed && p.Running {
				query, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
				groups, queryErr := env.CurrentGroups(query, p)
				cancel()
				if queryErr == nil {
					*s.CurrentNodes = nodeSelection(groups)
				}
			}
		}
		if name == "start" && s.State == "running" {
			env.OnGroups = func(n int) {
				if opt.json {
					s.APIStatus = localizedGroupStatus("zh-CN", n)
				} else {
					s.APIStatus = groupStatus(n)
				}
			}
			err = env.VerifyStarted(ctx, s.Target.Unit)
		}
	}
	if opt.json {
		// Preserve the original wire labels for existing status consumers.
		s.Management = managementLabel(s.Management, func(key string) string { return i18n.Text("zh-CN", key) })
		if e := json.NewEncoder(os.Stdout).Encode(s); e != nil {
			return e
		}
	} else {
		opt.out.status(s)
	}
	return err
}
