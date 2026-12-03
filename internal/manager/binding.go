package manager

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

type Binding struct {
	Kind       string   `json:"kind"`
	Binary     string   `json:"binary,omitempty"`
	WorkDir    string   `json:"workdir,omitempty"`
	Configs    []string `json:"configs,omitempty"`
	ConfigDirs []string `json:"config_dirs,omitempty"`
	Unit       string   `json:"unit,omitempty"`
	Scope      string   `json:"scope,omitempty"`
}

func (b Binding) Label() string {
	if b.Kind == "systemd" {
		if b.Scope == "user" {
			return b.Unit + i18n.T("binding.user.service")
		}
		return b.Unit + i18n.T("binding.system.service")
	}
	return b.Binary
}

func resolve(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

func Executable(name, work string, configs, dirs []string) (Binding, error) {
	bin, err := corePath(name)
	if err != nil {
		return Binding{}, fmt.Errorf(i18n.T("binding.core.lookup"), name, err)
	}
	work, err = filepath.Abs(work)
	if err != nil {
		return Binding{}, err
	}
	if err := checkPath(work, true); err != nil {
		return Binding{}, err
	}
	b := Binding{Kind: "executable", Binary: bin, WorkDir: work}
	if len(configs)+len(dirs) == 0 {
		configs = []string{"config.json"}
	}
	for _, file := range configs {
		path := resolve(work, file)
		if err := checkPath(path, false); err != nil {
			return Binding{}, err
		}
		b.Configs = append(b.Configs, path)
	}
	for _, dir := range dirs {
		path := resolve(work, dir)
		if err := checkPath(path, true); err != nil {
			return Binding{}, err
		}
		b.ConfigDirs = append(b.ConfigDirs, path)
	}
	return b, b.validate()
}

func corePath(name string) (string, error) {
	path, err := exec.LookPath(name)
	if err != nil {
		return "", err
	}
	path, err = filepath.Abs(path)
	if err != nil || runtime.GOOS != "windows" {
		return path, err
	}
	if !strings.EqualFold(filepath.Ext(path), ".exe") {
		return "", errors.New(i18n.T("binding.exe.path"))
	}
	// Scoop typically places a launcher on PATH. Record the actual core so
	// its process handle and console can be identified on subsequent calls.
	shim := strings.TrimSuffix(path, filepath.Ext(path)) + ".shim"
	data, err := os.ReadFile(shim)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil
	}
	if err != nil {
		return "", err
	}
	key, value, ok := strings.Cut(strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff")), "=")
	target := strings.Trim(strings.TrimSpace(value), "\"")
	if !ok || strings.TrimSpace(key) != "path" || strings.ContainsAny(target, "\r\n") ||
		!filepath.IsAbs(target) || !strings.EqualFold(filepath.Ext(target), ".exe") {
		return "", fmt.Errorf(i18n.T("binding.launcher.args"), shim)
	}
	if err := checkPath(target, false); err != nil {
		return "", err
	}
	return target, nil
}

func checkPath(path string, directory bool) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if directory && !info.IsDir() {
		return fmt.Errorf(i18n.T("binding.path.directory"), path)
	}
	if !directory && !info.Mode().IsRegular() {
		return fmt.Errorf(i18n.T("binding.path.file"), path)
	}
	return nil
}

// A literal service name, never a systemctl option, pattern or template.
var unitName = regexp.MustCompile(`^[a-zA-Z0-9_.:@\\-]+\.service$`)

func Service(unit, scope string) (Binding, error) {
	b := Binding{Kind: "systemd", Unit: unit, Scope: scope}
	return b, b.validate()
}

func (b Binding) validate() error {
	switch b.Kind {
	case "systemd":
		if runtime.GOOS != "linux" {
			return errors.New(i18n.T("binding.systemd.linux"))
		}
		if b.Scope != "system" && b.Scope != "user" {
			return errors.New(i18n.T("binding.scope"))
		}
		if !unitName.MatchString(b.Unit) || strings.HasPrefix(b.Unit, "-") || strings.HasSuffix(b.Unit, "@.service") {
			return fmt.Errorf(i18n.T("binding.unit.name"), b.Unit)
		}
	case "executable":
		if !filepath.IsAbs(b.Binary) || !filepath.IsAbs(b.WorkDir) || len(b.Configs)+len(b.ConfigDirs) == 0 {
			return errors.New(i18n.T("binding.exe.incomplete"))
		}
		for _, paths := range [][]string{b.Configs, b.ConfigDirs} {
			for _, p := range paths {
				if !filepath.IsAbs(p) {
					return fmt.Errorf(i18n.T("binding.config.absolute"), p)
				}
			}
		}
	default:
		return fmt.Errorf(i18n.T("binding.unknown"), b.Kind)
	}
	return nil
}

func (b Binding) runArgs() []string {
	args := []string{"run", "-D", b.WorkDir}
	for _, path := range b.Configs {
		args = append(args, "-c", path)
	}
	for _, path := range b.ConfigDirs {
		args = append(args, "-C", path)
	}
	return args
}
