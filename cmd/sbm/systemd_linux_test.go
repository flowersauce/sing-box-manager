package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"

	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBoundJournal(t *testing.T) {
	bin := isolatedCLI(t)
	dir := fakeSystemd(t)
	stub := `#!/bin/sh
printf '%s\n' "$@" > "$FAKE_SYSTEMD/journal-args"
if [ -n "$JOURNAL_FAILURE" ]; then echo denied >&2; exit 1; fi
echo 'fixture entry'
for arg; do
  if [ "$arg" = --follow ]; then exec sleep 30; fi
done
`
	if err := os.WriteFile(filepath.Join(dir, "journalctl"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	mustFail(t, bin, "sing-box", "logs")
	seedService(t)
	mustFail(t, bin, "sing-box", "logs", "-n", "-1")
	argsPath := filepath.Join(dir, "journal-args")
	if _, err := os.Stat(argsPath); !os.IsNotExist(err) {
		t.Fatal("invalid invocation reached journalctl", err)
	}
	checkArgs := func(want ...string) {
		t.Helper()
		b, err := os.ReadFile(argsPath)
		if err != nil || string(b) != strings.Join(want, "\n")+"\n" {
			t.Fatalf("journal arguments %q, want %v, err %v", b, want, err)
		}
	}
	if got := string(invoke(t, bin, "sing-box", "logs")); got != "fixture entry\n" {
		t.Fatalf("stdout = %q", got)
	}
	checkArgs("--no-pager", "--lines=50", "--system", "--unit=fixture.service")
	t.Setenv("JOURNAL_FAILURE", "1")
	if b, err := exec.Command(bin, "sing-box", "logs").CombinedOutput(); err == nil || !strings.Contains(string(b), "denied") {
		t.Fatalf("journal diagnostic: %q, %v", b, err)
	}
	t.Setenv("JOURNAL_FAILURE", "")
	invoke(t, bin, "sing-box", "logs", "-n", "100", "--json")
	checkArgs("--no-pager", "--lines=100", "--system", "--unit=fixture.service", "--output=json")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "sing-box", "logs", "-n", "0", "-f")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || line != "fixture entry\n" {
		t.Fatalf("follow did not stream: %q, %v", line, err)
	}
	checkArgs("--no-pager", "--lines=0", "--system", "--unit=fixture.service", "--follow")
	if err = cmd.Process.Signal(os.Interrupt); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 130 || ctx.Err() != nil {
		t.Fatalf("interrupt exit: %v, context: %v", err, ctx.Err())
	}
}

// Every systemctl call, including the restore path, goes to a
// disposable file-backed service. No connection to the machine's system bus.
func fakeSystemd(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	t.Setenv("FAKE_SYSTEMD", dir)
	if err := os.WriteFile(filepath.Join(dir, "active"), []byte("active\n"), 0600); err != nil {
		t.Fatal(err)
	}
	stub := `#!/bin/bash
set -eu
cd "$FAKE_SYSTEMD"
echo "$*" >> calls
unit="${!#}"
verb=
for arg; do
  case "$arg" in show|start|stop|is-active) verb=$arg;; esac
done
case "$verb" in
  show)
    if [[ "$unit" == *.timer ]]; then cat timer; exit; fi
    if [[ "$unit" != fixture.service ]]; then echo LoadState=not-found; exit 4; fi
    if [[ "${DENY_READ:-}" ]]; then echo "access denied" >&2; exit 1; fi
    if [[ "$*" == *"--value"* ]]; then cat active; exit; fi
    echo LoadState=loaded
    echo "ActiveState=$(cat active)"
    if [[ "$(cat active)" == active ]]; then echo SubState=running; echo MainPID=1234; else echo SubState=dead; echo MainPID=0; fi
    echo 'ExecStart={ path=/fixture/core ; argv[]=/fixture/core run -c fixture.json ; ignore_errors=no ; }'
    echo WorkingDirectory=/fixture
    ;;
  is-active) [[ "$(cat active)" == active ]];;
  start)
    [[ "$unit" == fixture.service ]] || exit 5
    if [[ "${FAIL_START:-}" && -z "${NATIVE_RECOVERY:-}" ]]; then echo denied >&2; exit 1; fi
    echo active > active;;
  stop)
    if [[ "$unit" == *.timer ]]; then echo dead > timer; exit; fi
    [[ "$unit" == fixture.service ]] || exit 5
    echo inactive > active;;
  *) exit 7;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(stub), 0700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestSystemdBinding(t *testing.T) {
	bin := isolatedCLI(t)
	dir := fakeSystemd(t)
	seedService(t)
	if s := observe(t, bin); s.State != "running" || s.PID != 1234 {
		t.Fatal(s)
	}
	mustFail(t, bin, "init", "--bind-only", "--service", "missing.service")
	for _, unit := range []string{"--all", "*.service", "sing-box@.service", "x.service y.service"} {
		mustFail(t, bin, "init", "--bind-only", "--service", unit)
	}
	invoke(t, bin, "sing-box", "stop")
	if s := observe(t, bin); s.State != "stopped" {
		t.Fatal(s)
	}
	invoke(t, bin, "sing-box", "start")
	data, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []string{"start", "stop"} {
		want := "--system --no-pager --no-ask-password " + action + " -- fixture.service"
		if !strings.Contains(string(data), want) {
			t.Fatalf("missing %q: %s", want, data)
		}
	}
	t.Setenv("DENY_READ", "yes")
	cmd := exec.Command(bin, "sing-box", "status", "--json")
	out, err := cmd.Output()
	if err == nil || !strings.Contains(string(out), `"state":"unknown"`) {
		t.Fatalf("%s / %v", out, err)
	}
}

func TestStoredBindingRequiresSystemService(t *testing.T) {
	bin := isolatedCLI(t)
	dir := fakeSystemd(t)
	config := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "sbm")
	if err := os.MkdirAll(config, 0700); err != nil {
		t.Fatal(err)
	}
	for _, binding := range []string{
		`{"kind":"executable","unit":"fixture.service","scope":"system"}`,
		`{"kind":"systemd","unit":"fixture.service","scope":"user"}`,
		`{"kind":"systemd","unit":"--all","scope":"system"}`,
	} {
		if err := os.WriteFile(filepath.Join(config, "binding.json"), []byte(binding), 0600); err != nil {
			t.Fatal(err)
		}
		mustFail(t, bin, "sing-box", "stop")
	}
	if _, err := os.Stat(filepath.Join(dir, "calls")); !os.IsNotExist(err) {
		t.Fatal("invalid binding reached systemctl", err)
	}
}

func TestConcurrentSystemServiceStarts(t *testing.T) {
	bin := isolatedCLI(t)
	dir := fakeSystemd(t)
	seedService(t)
	invoke(t, bin, "sing-box", "stop")
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- exec.Command(bin, "sing-box", "start", "--no-input").Run() }()
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(calls), " start -- fixture.service"); n != 1 {
		t.Fatalf("%d start calls, want one: %s", n, calls)
	}
}

func TestManualAcceptanceScript(t *testing.T) {
	for _, scenario := range []string{"preflight", "wrong binding", "unhealthy baseline", "timer failed", "success", "recovery"} {
		t.Run(scenario, func(t *testing.T) {
			if os.Geteuid() == 0 && (scenario == "success" || scenario == "timer failed" || scenario == "recovery") {
				t.Skip("live-mode script requires an ordinary user")
			}
			bin := isolatedCLI(t)
			dir := fakeSystemd(t)
			seedService(t)
			sudo := `#!/bin/bash
set -eu
cd "$FAKE_SYSTEMD"
echo "$*" >> sudo-calls
if [[ "$1" == -v ]]; then exit; fi
[[ "$1" == -n ]] || exit 8
shift
case "$1" in
 /usr/bin/systemd-run)
   [[ "$*" == *"--on-active=90s"*" /usr/bin/systemctl --system start -- fixture.service" ]] || exit 8
   [[ -z "${FAIL_TIMER:-}" ]] || exit 1
   echo waiting > timer;;
 /usr/bin/systemctl) shift; NATIVE_RECOVERY=yes exec "$FAKE_SYSTEMD/systemctl" "$@";;
 *) exit 8;;
esac
`
			if err := os.WriteFile(filepath.Join(dir, "sudo"), []byte(sudo), 0700); err != nil {
				t.Fatal(err)
			}
			unit := "fixture.service"
			if scenario == "wrong binding" {
				unit = "other.service"
			}
			args := []string{"../../scripts/test-systemd.sh", "--sbm", bin, "--unit", unit}
			if scenario != "preflight" {
				args = append(args, "--run")
			}
			probe := "true"
			switch scenario {
			case "unhealthy baseline":
				probe = "false"
			case "timer failed":
				t.Setenv("FAIL_TIMER", "yes")
			case "recovery":
				t.Setenv("FAIL_START", "yes")
			}
			args = append(args, "--", probe)
			out, err := exec.Command("bash", args...).CombinedOutput()
			pass := scenario == "preflight" || scenario == "success"
			if (err == nil) != pass {
				t.Fatalf("exit %v: %s", err, out)
			}
			calls, e := os.ReadFile(filepath.Join(dir, "calls"))
			if e != nil {
				t.Fatal(e)
			}
			stopped := strings.Contains(string(calls), " stop -- fixture.service")
			if stopped != (scenario == "recovery" || scenario == "success") {
				t.Fatalf("unexpected stop: %s", calls)
			}
			if scenario == "recovery" && !strings.Contains(string(out), "原服务和代理请求已恢复") {
				t.Fatalf("missing recovery: %s", out)
			}
			if s := observe(t, bin); s.State != "running" {
				t.Fatalf("initial state lost: %v", s)
			}
			if scenario == "preflight" {
				if _, e := os.Stat(filepath.Join(dir, "sudo-calls")); !os.IsNotExist(e) {
					t.Fatal("preflight requested privilege")
				}
			}
		})
	}
}

// Exercise the live renderer's spacing and filter input on a narrow terminal.
func TestNodePromptPTY(t *testing.T) {
	const key = "SBM_NODE_PROMPT_PTY"
	if os.Getenv(key) == "1" {
		ui := terminalDisplay(os.Stderr)
		tag, err := ui.nodePrompt("PROXY", "Tokyo", []unitsetup.Node{{Tag: "Tokyo"}, {Tag: "Singapore-with-long-name", DelayMS: 200}}).run(t.Context(), func(ctx context.Context, publish func([]unitsetup.Node)) error {
			publish([]unitsetup.Node{{Tag: "Singapore-with-long-name", DelayMS: 123}})
			<-ctx.Done() // The second node stays pending while the user selects.
			return ctx.Err()
		})
		if err != nil || tag != "Singapore-with-long-name" {
			t.Fatalf("selected %q: %v", tag, err)
		}
		fmt.Fprintln(ui, ui.completed("已选择", tag))
		return
	}
	script, err := exec.LookPath("script")
	if err != nil {
		t.Skip("util-linux script required")
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(key, "1")
	t.Setenv("SBM_PTY_BIN", bin)
	t.Setenv("NO_COLOR", "1")
	t.Setenv("TERM", "dumb")
	t.Setenv("SHELL", "/bin/sh")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, script, "-qec", `stty cols 32 rows 16; exec "$SBM_PTY_BIN" -test.run='^TestNodePromptPTY$'`, "/dev/null")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var transcript strings.Builder
	reader := bufio.NewReader(out)
	sent := false
	for {
		b, err := reader.ReadByte()
		if err != nil {
			break
		}
		transcript.WriteByte(b)
		if !sent && strings.HasSuffix(transcript.String(), "输入关键词") {
			_, err = in.Write([]byte("sINg\x14"))
			if err != nil {
				t.Fatal(err)
			}
			sent = true
		}
		if sent && strings.HasSuffix(transcript.String(), "123 ms") {
			if _, err := in.Write([]byte("\r")); err != nil {
				t.Fatal(err)
			}
		}
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err, transcript.String())
	}
	view := transcript.String()
	if !strings.HasPrefix(view, "\r\n") || !strings.Contains(view, "123 ms") || !strings.Contains(view, "✓ 已选择  Singapore-with-long-name") {
		t.Fatalf("PTY output %q", view)
	}
}

func TestStatusAlias(t *testing.T) {
	bin := isolatedCLI(t)
	fakeSystemd(t)
	seedService(t)
	for _, flags := range [][]string{nil, {"--json"}} {
		got := string(invoke(t, bin, flags...))
		want := string(invoke(t, bin, append([]string{"sing-box", "status"}, flags...)...))
		if got != want {
			t.Fatalf("alias mismatch: %s / %s", got, want)
		}
		if len(flags) == 0 && (!strings.Contains(got, "fixture.service") || !strings.Contains(got, "暂时无法读取")) {
			t.Fatal(got)
		}
	}
	invoke(t, bin, "sing-box", "stop")
	if got := string(invoke(t, bin)); strings.Contains(got, "当前节点") {
		t.Fatal(got)
	}
}
