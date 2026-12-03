//go:build linux

package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
)

func TestLanguagePreference(t *testing.T) {
	bin := isolatedCLI(t)
	t.Setenv("LC_ALL", "C")
	language := func(args ...string) string {
		return strings.TrimSpace(string(invoke(t, bin, append([]string{"settings", "language"}, args...)...)))
	}
	check := func(got, want string) {
		t.Helper()
		if !strings.Contains(got, want) {
			t.Fatalf("expected %q in %q", want, got)
		}
	}
	check(language("--json"), `{"language":"auto","effective_language":"en"}`)
	wire := invoke(t, bin, "sing-box", "status", "--json")
	check(language("zh-CN"), "显示语言")
	check(string(invoke(t, bin, "--help")), "用法")
	if got := invoke(t, bin, "sing-box", "status", "--json"); !bytes.Equal(wire, got) {
		t.Fatal(string(got))
	}
	check(language("--no-input"), "简体中文")
	t.Setenv("LC_ALL", "zh_CN.UTF-8")
	check(language("en"), "Display language")
	check(string(invoke(t, bin, "help", "profile", "edit")), "Edit the profile name")
	out, err := exec.Command(bin, "settings", "language", "invalid").CombinedOutput()
	if err == nil {
		t.Fatal("accepted unknown language")
	}
	check(string(out), "Unsupported language")
	check(language("--json"), `{"language":"en","effective_language":"en"}`)
	// A privileged helper receives the resolved locale independent of its user's preference.
	check(string(invoke(t, bin, "__language", "zh-CN", "init", "--help")), "接入")
	check(language("auto", "--json"), `{"language":"auto","effective_language":"zh-CN"}`)
	t.Setenv("LC_ALL", "C.UTF-8")
	check(language("--no-input"), "Follow system (English)")
}
