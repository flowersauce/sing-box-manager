package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
	"golang.org/x/term"
)

const (
	red    = termenv.ANSIColor(1)
	green  = termenv.ANSIColor(2)
	yellow = termenv.ANSIColor(3)
	cyan   = termenv.ANSIColor(6)
)

// Padding and promptkit's final line truncation both use DefaultCondition.
// The terminal's ambiguous-width setting is independent of the UI language.
func init() {
	if os.Getenv("RUNEWIDTH_EASTASIAN") == "" {
		runewidth.DefaultCondition.EastAsianWidth = false
	}
}

type display struct {
	*termenv.Output
	started *bool
}

func (d display) beginInteraction() {
	if d.started != nil && !*d.started {
		fmt.Fprintln(d)
		*d.started = true
	}
}

func terminalDisplay(f *os.File) (display, func() error) {
	output := termenv.NewOutput(f)
	if supportsColor(f, output.Profile) {
		if restore, err := termenv.EnableVirtualTerminalProcessing(output); err == nil {
			output.Profile = termenv.ANSI
			return display{Output: output, started: new(bool)}, restore
		}
	}
	output.Profile = termenv.Ascii
	return display{Output: output, started: new(bool)}, func() error { return nil }
}

func supportsColor(f *os.File, profile termenv.Profile) bool {
	if !term.IsTerminal(int(f.Fd())) || os.Getenv("NO_COLOR") != "" || os.Getenv("CLICOLOR") == "0" {
		return false
	}
	switch os.Getenv("TERM") {
	case "dumb":
		return false
	case "xterm", "screen", "tmux":
		// These names support the basic palette even without a *-color suffix.
		return true
	}
	return profile != termenv.Ascii
}

func (d display) color(s string, fg termenv.Color) string {
	return d.String(s).Foreground(fg).String()
}

func (d display) muted(s string) string { return d.String(s).Faint().String() }

func (d display) focus(s string) string {
	return d.String(s).Foreground(cyan).Bold().String()
}

func (d display) completed(label, value string) string {
	return d.color("✓", green) + " " + d.muted(label) + "  " + value
}

var statusLabels = map[string]struct {
	text  string
	color termenv.Color
}{
	"running":      {"status.running", green},
	"stopped":      {"status.stopped", nil},
	"unbound":      {"status.unbound", nil},
	"unknown":      {"status.unknown", yellow},
	"external":     {"status.external", nil},
	"failed":       {"status.failed", red},
	"active":       {"status.active", green},
	"activating":   {"status.activating", yellow},
	"deactivating": {"status.deactivating", yellow},
	"reloading":    {"status.reloading", yellow},
	"refreshing":   {"status.refreshing", yellow},
	"maintenance":  {"status.maintenance", yellow},
}

func (d display) overview(s manager.Status) {
	d.status(manager.Status{State: s.State, Profile: s.Profile, Autostart: s.Autostart})
	if s.Management == unitsetup.ManagementDrift {
		hint := s.ConfigEntry
		if !strings.Contains(hint, "sbm ") {
			hint += i18n.T("status.details")
		}
		fmt.Fprintln(d, d.color(i18n.T("status.drift"), yellow), hint)
	}
}

func (d display) status(s manager.Status) {
	var rows [][2]string
	width := 8
	row := func(label, value string) {
		if value != "" {
			rows = append(rows, [2]string{label, value})
			width = max(width, runewidth.StringWidth(label))
		}
	}
	if s.Target != nil {
		row(i18n.T("status.target"), s.Target.Label())
	}
	state := s.State
	if label, ok := statusLabels[state]; ok {
		state = d.color(i18n.T(label.text), label.color)
	}
	if s.PID != 0 {
		state += d.muted(fmt.Sprintf(" (PID %d)", s.PID))
	}
	if s.SubState != "" && s.SubState != s.State && !(s.State == "stopped" && s.SubState == "dead") {
		state += d.muted(" [" + s.SubState + "]")
	}
	row(i18n.T("status.state"), state)
	row(i18n.T("profile.active"), s.Profile)
	row(i18n.T("status.autostart"), autostartLabel(s.Autostart))
	row(i18n.T("api.label"), s.APIStatus)
	if s.Management != "" {
		row(i18n.T("status.config.entry"), managementLabel(s.Management, i18n.T)+"  "+s.ConfigEntry)
	}
	if s.Target != nil && s.Target.Kind == "executable" {
		row(i18n.T("status.work.dir"), s.Target.WorkDir)
		row(i18n.T("status.config.files"), strings.Join(s.Target.Configs, ", "))
		row(i18n.T("status.config.dirs"), strings.Join(s.Target.ConfigDirs, ", "))
		row(i18n.T("status.start.log"), s.Log)
	} else if s.Target != nil {
		row(i18n.T("status.start.command"), s.ExecStart)
		row(i18n.T("status.work.dir"), s.ServiceWorkDir)
	}
	for _, r := range rows {
		fmt.Fprintf(d, "%s  %s\n", d.muted(runewidth.FillRight(r[0], width)), r[1])
	}
}

func autostartLabel(state string) string {
	switch state {
	case "enabled":
		return i18n.T("state.enabled")
	case "disabled":
		return i18n.T("state.disabled")
	default:
		return state
	}
}

func showProgress(message string) func() {
	if !term.IsTerminal(int(os.Stderr.Fd())) {
		return func() {}
	}
	if os.Getenv("TERM") == "dumb" {
		fmt.Fprintln(os.Stderr, message)
		return func() {}
	}
	fmt.Fprint(os.Stderr, message)
	return func() { fmt.Fprint(os.Stderr, "\r\x1b[2K") }
}

func managementLabel(state string, translate func(string) string) string {
	switch state {
	case unitsetup.ManagementActive:
		return translate("status.managed")
	case unitsetup.ManagementDrift:
		return translate("status.drift")
	default:
		return state
	}
}
