//go:build linux

package main

import (
	"errors"
	"fmt"
	"slices"
	"text/template"

	"github.com/erikgeiser/promptkit"
	"github.com/erikgeiser/promptkit/selection"
	"github.com/erikgeiser/promptkit/textinput"
	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
)

func (d display) promptFuncs() template.FuncMap {
	return template.FuncMap{"tr": i18n.T, "question": func(s string) string { return d.color(s, yellow) }, "selected": func(s string) string { return d.color(s, green) }, "focus": d.focus, "hint": d.muted, "completed": d.completed}
}

func (d display) selectPrompt(label string, choices []string) *selection.Selection[string] {
	d.beginInteraction()
	p := selection.New(label, choices)
	// Reuse the terminal output so Bubble Tea does not query the terminal's RGB values.
	p.Output, p.ColorProfile = d.Output, d.Profile
	p.ExtendedTemplateFuncs = d.promptFuncs()
	p.ExtendedTemplateFuncs["choiceLabel"] = func(s string) string { return s }
	p.ExtendedTemplateFuncs["note"] = func(string) string { return "" }
	p.Filter = nil
	p.PageSize = 8
	p.KeyMap.Abort = []string{"esc", "ctrl+c"}
	p.KeyMap.ClearFilter = nil
	p.Template = `{{question "?"}} {{.Prompt}}
{{if .IsFiltered}}  {{tr "prompt.filter"}}  {{.FilterInput}}
{{if not .NChoices}}  {{tr "node.no.match"}}
{{end}}{{end}}{{range $i, $choice := .Choices}}{{if eq $.SelectedIndex $i}}{{selected (print "❯ " (choiceLabel $choice.String))}}{{else}}  {{choiceLabel $choice.String}}{{end}}{{note $choice.String}}
{{end}}
{{hint (tr "hint.move")}}`
	p.ResultTemplate = ""
	return p
}

// Return a stable choice ID while displaying its translated label.
func (d display) choicePrompt(question string, ids []string, label func(string) string) *selection.Selection[string] {
	p := d.selectPrompt(question, ids)
	p.ExtendedTemplateFuncs["choiceLabel"] = label
	return p
}

func (d display) textPrompt(label, initial string) *textinput.TextInput {
	d.beginInteraction()
	p := textinput.New(label)
	p.Output, p.ColorProfile = d.Output, d.Profile
	p.ExtendedTemplateFuncs = d.promptFuncs()
	p.InitialValue = initial
	p.Validate = func(s string) error {
		if s == "" {
			return fmt.Errorf(i18n.T("prompt.required"), label)
		}
		return nil
	}
	p.KeyMap.Abort = []string{"esc", "ctrl+c"}
	p.KeyMap.Clear = nil
	p.Template = `{{question "?"}} {{.Prompt}}
{{focus "❯"}} {{.Input}}{{with .ValidationError}}
  {{.}}{{end}}

{{hint (tr "hint.confirm")}}`
	p.ResultTemplate = `{{completed .Prompt .FinalValue}}{{"\n"}}`
	return p
}

func (d display) linkPrompt() *textinput.TextInput {
	p := d.textPrompt(i18n.T("profile.download.url"), "")
	p.Validate = validateLink
	return p
}

func (d display) profileName(initial, current string, names []string) (string, error) {
	p := d.textPrompt(i18n.T("profile.name"), initial)
	p.Validate = func(name string) error {
		if err := unitsetup.ValidateProfileName(name); err != nil {
			return err
		}
		if name != current && slices.Contains(names, name) {
			return fmt.Errorf(i18n.T("profile.exists"), name)
		}
		return nil
	}
	return p.RunPrompt()
}

func (d display) profileRestartPrompt(action, current, target string) *selection.Selection[string] {
	impact := i18n.T("profile.restart.impact")
	label := fmt.Sprintf(i18n.T("profile.select.question"), current, target) + impact
	confirm := "profile.confirm.select"
	if action == "update" {
		label = fmt.Sprintf(i18n.T("profile.update.question"), target) + impact
		confirm = "profile.confirm.update"
	}
	p := d.choicePrompt(label, []string{"prompt.cancel", confirm}, i18n.T)
	p.WrapMode = promptkit.HardWrap
	return p
}

func (d display) proxyPrompt(label string) *textinput.TextInput {
	p := d.textPrompt(label, "")
	p.Validate = func(value string) error {
		if value == "" {
			return errors.New(i18n.T("proxy.input.required"))
		}
		return validateProxy(value)
	}
	return p
}
