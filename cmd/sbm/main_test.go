//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"testing"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
)

// Re-exec the test binary so each invocation has a fresh process and storage.
func TestMain(m *testing.M) {
	if os.Getenv("SBM_CLI_TEST") == "1" {
		main()
		return
	}
	_ = i18n.Set("zh-CN")
	os.Exit(m.Run())
}

func isolatedCLI(t *testing.T) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	t.Setenv("SBM_CLI_TEST", "1")
	t.Setenv("GORACE", "atexit_sleep_ms=0")
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return bin
}

func mustFail(t *testing.T, bin string, args ...string) {
	t.Helper()
	if out, err := exec.Command(bin, args...).CombinedOutput(); err == nil {
		t.Fatalf("%v unexpectedly succeeded: %s", args, out)
	}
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

func TestInitRejectsBindingOnly(t *testing.T) {
	bin := isolatedCLI(t)
	for _, args := range [][]string{{"--user"}, {"--bind-only"}, {"--service", "other.service"}} {
		mustFail(t, bin, append([]string{"init"}, args...)...)
	}
	if got := observe(t, bin); got.State != "unbound" {
		t.Fatal(got)
	}
}

func seedService(t *testing.T) {
	t.Helper()
	b, err := manager.Service("fixture.service")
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
	bin := isolatedCLI(t)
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
