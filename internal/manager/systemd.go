package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

const ErrUnitMissing = i18n.MessageError("systemd.unit.missing")

func systemctl(ctx context.Context, scope string, interactive bool, args ...string) (string, error) {
	opts := []string{"--" + scope, "--no-pager"}
	if !interactive {
		opts = append(opts, "--no-ask-password")
	}
	cmd := exec.CommandContext(ctx, "systemctl", append(opts, args...)...)
	if interactive {
		cmd.Stdin = os.Stdin
		cmd.Stderr = os.Stderr
		cmd.Stdout = os.Stderr
		return "", cmd.Run()
	}
	out, err := cmd.Output()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && len(exit.Stderr) > 0 {
		return string(out), fmt.Errorf("systemctl %s: %s", args[0], strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}

// Discover reads names only. An unavailable user/system bus does not prevent
// binding an explicitly named target or finding an executable on PATH.
func Discover(ctx context.Context) []Binding {
	var found []Binding
	if runtime.GOOS == "linux" {
		for _, scope := range []string{"system", "user"} {
			for _, verb := range []string{"list-units", "list-unit-files"} {
				read, cancel := context.WithTimeout(ctx, 2*time.Second)
				out, _ := systemctl(read, scope, false, verb, "--type=service", "--all", "--no-legend", "--plain", "sing-box.service", "sing-box@*.service")
				cancel()
				for _, line := range strings.Split(out, "\n") {
					fields := strings.Fields(line)
					if len(fields) == 0 {
						continue
					}
					unit := fields[0]
					if unit != "sing-box.service" && !strings.HasPrefix(unit, "sing-box@") {
						continue
					}
					b, err := Service(unit, scope)
					if err == nil && !slices.ContainsFunc(found, func(v Binding) bool { return v.Unit == unit && v.Scope == scope }) {
						found = append(found, b)
					}
				}
			}
		}
	}
	// For identical names, keep the system unit ahead of the user unit.
	sort.SliceStable(found, func(i, j int) bool { return found[i].Unit < found[j].Unit })
	if bin, err := corePath("sing-box"); err == nil {
		found = append(found, Binding{Kind: "executable", Binary: bin})
	}
	return found
}

// ServiceStatus reads the effective unit, including local drop-ins.
func ServiceStatus(ctx context.Context, b Binding) (Status, error) {
	s := Status{Target: &b, State: "unknown"}
	read, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := systemctl(read, b.Scope, false, "show", "--property=LoadState,ActiveState,SubState,MainPID,ExecStart,WorkingDirectory,UnitFileState", "--", b.Unit)
	var load, active string
	for _, line := range strings.Split(out, "\n") {
		key, val, _ := strings.Cut(line, "=")
		switch key {
		case "UnitFileState":
			s.Autostart = val
		case "LoadState":
			load = val
		case "ActiveState":
			active = val
		case "SubState":
			s.SubState = val
		case "MainPID":
			s.PID, _ = strconv.Atoi(val)
		case "WorkingDirectory":
			s.ServiceWorkDir = val
		case "ExecStart":
			// For display only. Always let systemd execute its own definition.
			_, argv, ok := strings.Cut(val, " ; argv[]=")
			if ok {
				s.ExecStart, _, _ = strings.Cut(argv, " ; ignore_errors=")
			} else {
				s.ExecStart = val
			}
		}
	}
	if load == "not-found" {
		return s, fmt.Errorf("%w: %s (%s)", ErrUnitMissing, b.Unit, b.Scope)
	}
	if err != nil {
		return s, err
	}
	switch active {
	case "active":
		s.State = "active"
		if s.SubState == "running" {
			s.State = "running"
		}
	case "inactive":
		s.State = "stopped"
	case "failed", "activating", "deactivating", "reloading", "refreshing", "maintenance":
		s.State = active
	default:
		return s, fmt.Errorf(i18n.T("systemd.state.unknown"), b.Unit, active)
	}
	return s, nil
}

func changeService(ctx context.Context, b Binding, action string, interactive bool) (Status, error) {
	status, err := ServiceStatus(ctx, b)
	if err != nil {
		return status, err
	}
	expected := "running"
	if action == "stop" {
		expected = "stopped"
	}
	reached := func(s Status) bool { return s.State == expected || (action == "start" && s.State == "active") }
	if reached(status) {
		return status, nil
	}
	_, err = systemctl(ctx, b.Scope, interactive, action, "--", b.Unit)
	if err != nil {
		return status, fmt.Errorf("%s %s (%s): %w", action, b.Unit, b.Scope, err)
	}
	status, err = ServiceStatus(ctx, b)
	if err == nil && !reached(status) {
		err = fmt.Errorf(i18n.T("systemd.state.after"), action, b.Unit, status.State)
	}
	return status, err
}

func Autostart(ctx context.Context, b Binding, mode string, interactive bool) (Status, error) {
	s, err := ServiceStatus(ctx, b)
	if err != nil || mode == "" {
		return s, err
	}
	action, want := "enable", "enabled"
	if mode == "off" {
		action, want = "disable", "disabled"
	}
	if s.Autostart == want {
		return s, nil
	}
	if _, err = systemctl(ctx, b.Scope, interactive, action, "--", b.Unit); err != nil {
		return s, err
	}
	s, err = ServiceStatus(ctx, b)
	if err == nil && s.Autostart != want {
		return s, fmt.Errorf(i18n.T("systemd.autostart.state"), b.Unit, s.Autostart)
	}
	return s, err
}
