//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
)

func settingsHelp() string {
	return fmt.Sprintf(i18n.T("settings.help"), strings.Join(i18n.Modes(), " | "))
}

func languageLabel(mode string) string {
	if mode == "auto" {
		return fmt.Sprintf(i18n.T("settings.auto"), i18n.Text(i18n.SystemLanguage(), "language.name"))
	}
	return i18n.Text(mode, "language.name")
}

func settingsCommand(args []string, opt options) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "-h" {
		fmt.Println(settingsHelp())
		return nil
	}
	if args[0] != "language" {
		return fmt.Errorf(i18n.T("settings.unknown"), args[0])
	}
	args = args[1:]
	flags := flag.NewFlagSet("settings language", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	opt.flags(flags)
	// Like profile select, accept flags on either side of the positional value.
	var mode string
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		mode, args = args[0], args[1:]
	}
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Println(settingsHelp())
			return nil
		}
		return fmt.Errorf(i18n.T("cli.parse.failed"), err, "sbm settings language")
	}
	if flags.NArg() == 1 && mode == "" {
		mode = flags.Arg(0)
	} else if flags.NArg() != 0 {
		return fmt.Errorf(i18n.T("cli.extra"), flags.Arg(0), "sbm settings language")
	}
	store, err := manager.UserStore()
	if err != nil {
		return err
	}
	if mode == "" {
		p, err := store.Preferences()
		if err != nil {
			return err
		}
		if !slices.Contains(i18n.Modes(), p.Language) {
			return fmt.Errorf(i18n.T("settings.invalid"), p.Language, strings.Join(i18n.Modes(), ", "))
		}
		if opt.interactive() {
			modes := i18n.Modes()
			i := slices.Index(modes, p.Language)
			modes[0], modes[i] = modes[i], modes[0]
			prompt := opt.prompt.choicePrompt(i18n.T("settings.language"), modes, languageLabel)
			choice, err := prompt.RunPrompt()
			if err != nil {
				return err
			}
			mode = choice
		} else {
			return printLanguage(opt, p.Language)
		}
	}
	if err := i18n.Set(mode); err != nil {
		return err
	}
	if err := store.SavePreferences(manager.Preferences{Language: mode}); err != nil {
		return err
	}
	return printLanguage(opt, mode)
}

func printLanguage(opt options, mode string) error {
	if opt.json {
		return json.NewEncoder(os.Stdout).Encode(struct {
			Language  string `json:"language"`
			Effective string `json:"effective_language"`
		}{mode, i18n.Active()})
	}
	fmt.Fprintln(opt.out, opt.out.completed(i18n.T("settings.language"), languageLabel(mode)))
	return nil
}
