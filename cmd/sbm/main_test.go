package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
)

// Re-exec the test binary so each invocation has a fresh process and storage.
// The copy named fixture-core stands in for sing-box; it only records arguments.
func TestMain(m *testing.M) {
	if os.Getenv("SBM_CLI_TEST") == "1" {
		if strings.HasPrefix(filepath.Base(os.Args[0]), "fixture-core") {
			if os.Getenv("SBM_FIXTURE_FAIL") != "" {
				os.Exit(23)
			}
			quit := make(chan os.Signal, 1)
			signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
			args, _ := json.Marshal(os.Args[1:])
			if err := os.WriteFile("fixture-run.json", args, 0600); err != nil {
				panic(err)
			}
			<-quit
			return
		}
		main()
		return
	}
	_ = i18n.Set("zh-CN")
	os.Exit(m.Run())
}

func isolatedCLI(t *testing.T) (binary, core, work string) {
	t.Helper()
	root := t.TempDir()
	for k, sub := range map[string]string{"XDG_CONFIG_HOME": "config", "XDG_STATE_HOME": "state", "LOCALAPPDATA": "local"} {
		t.Setenv(k, filepath.Join(root, sub))
	}
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	t.Setenv("SBM_CLI_TEST", "1")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	work = filepath.Join(root, "work with spaces")
	if err := os.Mkdir(work, 0700); err != nil {
		t.Fatal(err)
	}
	core = filepath.Join(root, "fixture-core")
	if runtime.GOOS == "windows" {
		core += ".exe"
	}
	data, err := os.ReadFile(binary)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(core, data, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "config.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	return binary, core, work
}

func invoke(t *testing.T, binary string, args ...string) []byte {
	t.Helper()
	var stderr bytes.Buffer
	cmd := exec.Command(binary, args...)
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v\n%s\n%s", args, err, out, stderr.Bytes())
	}
	return out
}

type observed struct {
	State string `json:"state"`
	PID   int    `json:"pid"`
}

func observe(t *testing.T, binary string) observed {
	t.Helper()
	var s observed
	if err := json.Unmarshal(invoke(t, binary, "sing-box", "status", "--json"), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestIndependentInvocations(t *testing.T) {
	bin, core, wd := isolatedCLI(t)
	if got := observe(t, bin); got.State != "unbound" {
		t.Fatal(got)
	}
	seedExecutable(t, core, wd, []string{"config.json"}, nil)
	if got := observe(t, bin); got.State != "stopped" {
		t.Fatal(got)
	}
	invoke(t, bin, "sing-box", "start")
	t.Cleanup(func() { invoke(t, bin, "sing-box", "stop") })
	first := observe(t, bin)
	if first.State != "running" || first.PID < 1 {
		t.Fatal(first)
	}
	invoke(t, bin, "sing-box", "start")
	if got := observe(t, bin); got != first {
		t.Fatalf("duplicate start: %v -> %v", first, got)
	}
	args, err := os.ReadFile(filepath.Join(wd, "fixture-run.json"))
	if err != nil {
		t.Fatal(err)
	}
	var runArgs []string
	if err := json.Unmarshal(args, &runArgs); err != nil {
		t.Fatal(err)
	}
	if strings.Join(runArgs, "|") != strings.Join([]string{"run", "-D", wd, "-c", filepath.Join(wd, "config.json")}, "|") {
		t.Fatal(runArgs)
	}
	invoke(t, bin, "sing-box", "stop", "--no-input")
	if got := observe(t, bin); got.State != "stopped" {
		t.Fatal(got)
	}
}

func TestInitRejectsBindingOnly(t *testing.T) {
	bin, _, _ := isolatedCLI(t)
	for _, args := range [][]string{{"--user"}, {"--bind-only"}, {"--service", "other.service"}} {
		mustFail(t, bin, append([]string{"init"}, args...)...)
	}
	if got := observe(t, bin); got.State != "unbound" {
		t.Fatal(got)
	}
}

// Seed a binding written by a previous SBM version.
func seedExecutable(t *testing.T, core, work string, configs, dirs []string) {
	t.Helper()
	b, err := manager.Executable(core, work, configs, dirs)
	if err != nil {
		t.Fatal(err)
	}
	seedBinding(t, b)
}
func seedService(t *testing.T, scope string) {
	t.Helper()
	b, err := manager.Service("fixture.service", scope)
	if err != nil {
		t.Fatal(err)
	}
	seedBinding(t, b)
}
func seedBinding(t *testing.T, b manager.Binding) {
	t.Helper()
	store, err := manager.UserStore()
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Bind(context.Background(), b); err != nil {
		t.Fatal(err)
	}
}

func TestActionHelp(t *testing.T) {
	bin, _, _ := isolatedCLI(t)
	for _, path := range [][]string{{"profile", "edit"}, {"profile", "select"}, {"sing-box", "node"}, {"sing-box", "autostart"}} {
		want := invoke(t, bin, append([]string{"help"}, path...)...)
		for _, flag := range []string{"-h", "--help"} {
			if got := invoke(t, bin, append(path, flag)...); !bytes.Equal(want, got) {
				t.Fatalf("%s: help differs", path)
			}
		}
	}
	mustFail(t, bin, "profile", "use", "--help")
	out, err := exec.Command(bin, "sing-box", "status", "extra").CombinedOutput()
	if err == nil || !bytes.Contains(out, []byte("sbm sing-box status --help")) {
		t.Fatal(string(out), err)
	}
	for _, args := range [][]string{{"on", "--json"}, {"--json", "on"}} {
		out, err := exec.Command(bin, append([]string{"sing-box", "autostart"}, args...)...).CombinedOutput()
		if err == nil || !bytes.Contains(out, []byte("绑定系统服务")) {
			t.Fatal(string(out), err)
		}
	}
}
