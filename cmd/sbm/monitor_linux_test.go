package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"time"

	"io"
	"strings"
	"testing"

	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
	"golang.org/x/term"
)

func TestRateOrder(t *testing.T) {
	if rateValue("↑1.6 kB/s ↓1 MB/s") != 1001600 || rateValue("-") != 0 {
		t.Fatal("incorrect combined rate")
	}
}
func TestMonitorCompletion(t *testing.T) {
	bin := isolatedCLI(t)
	for _, path := range [][]string{{"sing-box", "connection", "list"}, {"sing-box", "status"}, {}} {
		out := string(invoke(t, bin, append([]string{"__complete"}, path...)...))
		if !strings.Contains(out, "--watch\n") {
			t.Fatal(path, out)
		}
	}
}

func TestLiveConnectionLayout(t *testing.T) {
	plain := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	color := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.ANSI))}
	rows := []unitsetup.Connection{{Destination: "东京.example:443", Network: "tcp", Outbound: "tokyo", Total: "↑1 KiB ↓2 MiB", Inbound: "tun"}}
	for _, width := range []int{20, 32, 60, 80, 110, 140} {
		rows[0].Rate = ""
		idle := liveConnections(plain, rows, width, 8)
		rows[0].Rate = "↑1023.9 KiB/s ↓1.6 MiB/s"
		active := liveConnections(plain, rows, width, 8)
		if idle[0] != active[0] || runewidth.StringWidth(active[1]) != width {
			t.Fatalf("unstable header or divider at width %d", width)
		}
		for _, s := range active {
			if runewidth.StringWidth(s) > width || strings.Contains(s, "\x1b") {
				t.Fatalf("invalid plain row at %d: %q", width, s)
			}
		}
		if width >= 32 {
			for i, rate := range []string{"1023.9 KiB/s", "1.6 MiB/s"} {
				dashes := strings.Split(idle[2], "—")
				if len(dashes) != 3 || runewidth.StringWidth(strings.Join(dashes[:i+1], "—")+"—") != runewidth.StringWidth(strings.Split(active[2], rate)[0]+rate) {
					t.Fatalf("rate alignment at %d: %q -> %q", width, idle[2], active[2])
				}
			}
		}
	}
	rows[0].Destination = "test\x1b[2J\nend"
	styled := liveConnections(color, rows, 100, 8)[2]
	if strings.Contains(styled, "\x1b[2J") || strings.Contains(styled, "\n") || !strings.Contains(styled, "\x1b[32m") || !strings.Contains(styled, "\x1b[36m") {
		t.Fatalf("unsafe text or missing rate colors: %q", styled)
	}
}

func TestWatchRedraw(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	var out strings.Builder
	var screen watchScreen
	draw := func(rows []string, width, height int) string {
		t.Helper()
		out.Reset()
		frame := watchFrame(ui, rows, width, height, "Ctrl+C")
		if err := screen.draw(&out, frame, width); err != nil {
			t.Fatal(err)
		}
		if strings.ContainsAny(out.String(), "\r\n") || strings.Contains(out.String(), "\x1b[2J") {
			t.Fatalf("scroll or full clear: %q", out.String())
		}
		return out.String()
	}
	rows := []string{"column", "──────", "first", "second"}
	if got := draw(rows, 80, 6); !strings.Contains(got, "\x1b[5;1H\x1b[K\x1b[6;1H\x1b[K  Ctrl+C") {
		t.Fatalf("missing footer spacing: %q", got)
	}
	if got := draw(rows, 80, 6); got != "" {
		t.Fatalf("identical frame redrawn: %q", got)
	}
	rows[2] = "new"
	if got := draw(rows[:3], 80, 6); got != "\x1b[3;1H\x1b[Knew\x1b[4;1H\x1b[K" {
		t.Fatalf("incorrect row update after drop: %q", got)
	}
	if got := draw(rows, 30, 3); !strings.Contains(got, "\x1b[3;1H\x1b[K  Ctrl+C") || strings.Contains(got, "first") {
		t.Fatalf("incorrect resize: %q", got)
	}
}

func TestWatchScrollPausePTY(t *testing.T) {
	const child = "SBM_WATCH_TEST_PTY"
	if os.Getenv(child) == "1" {
		before, err := term.GetState(int(os.Stdin.Fd()))
		if err != nil {
			t.Fatal(err)
		}
		round := 0
		err = interactiveMonitor(t.Context(), func(context.Context) (monitorSample, error) {
			round++
			var rows []unitsetup.Connection
			for i := 1; i <= 5; i++ {
				rows = append(rows, unitsetup.Connection{Destination: fmt.Sprintf("row-%d-round-%d", i, round)})
			}
			return monitorSample{rows: rows}, nil
		})
		after, restoreErr := term.GetState(int(os.Stdin.Fd()))
		if err != nil || restoreErr != nil || !reflect.DeepEqual(before, after) {
			t.Fatalf("terminal not restored after watch: %v / %v", err, restoreErr)
		}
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
	t.Setenv(child, "1")
	t.Setenv("SBM_PTY_BIN", bin)
	t.Setenv("SHELL", "/bin/sh")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("NO_COLOR", "1")
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, script, "-qec", `stty rows 6 cols 100; exec "$SBM_PTY_BIN" -test.run='^TestWatchScrollPausePTY$'`, "/dev/null")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	steps := []struct{ until, send string }{
		{"1–2/5", " "},
		{"已暂停 · 空格 继续", "\x1b[<65;12;3M"},
		{"2–3/5", "\x1b[B"},
		{"3–4/5", "\x1b[6~"},
		{"4–5/5", "\x1b[5~"},
		{"2–3/5", "\x1b[<64;12;3M"},
		{"1–2/5", " "},
		{"空格 暂停", ""},
		{"row-1-round-", "\x03"},
	}
	step := 0
	var transcript strings.Builder
	reader := bufio.NewReader(out)
	for {
		b, err := reader.ReadByte()
		if err != nil {
			break
		}
		transcript.WriteByte(b)
		if step < len(steps) && strings.HasSuffix(transcript.String(), steps[step].until) {
			if _, err := io.WriteString(in, steps[step].send); err != nil {
				t.Fatal(err)
			}
			step++
		}
	}
	if err := cmd.Wait(); err != nil || step != len(steps) || strings.Contains(transcript.String(), "^[[") {
		t.Fatalf("step %d, exit %v: %q", step, err, transcript.String())
	}
}

func TestWatchMouseFallback(t *testing.T) {
	// Legacy clicks can contain literal spaces; consume the whole mouse report.
	stream := "\x1b[M !!\x1b[Ma!!\x1b[M`!!\x1bOA\x1bOB \x03"
	keys := make(chan watchKey, len(stream))
	readWatchKeys(t.Context(), strings.NewReader(stream), keys)
	var got []watchKey
	for key := range keys {
		got = append(got, key)
	}
	want := []watchKey{keyDown, keyUp, keyUp, keyDown, keyPause, keyQuit}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestConnectionCopyAndOrder(t *testing.T) {
	rows := []unitsetup.Connection{{Destination: "full.example:443", Outbound: "proxy", Total: "↑1 KiB ↓2 KiB", Network: "tcp", Inbound: "tun", Rate: "↑1 B/s ↓2 B/s"}}
	lines := connectionLines(rows, 0)
	if len(lines) != 3 || !strings.Contains(lines[1], "──") || strings.Join(strings.Fields(lines[2]), " ") != "full.example:443 proxy ↑1 KiB ↓2 KiB tcp tun" {
		t.Fatal(lines)
	}
	var out strings.Builder
	if err := copyConnections(&out, rows); err != nil {
		t.Fatal(err)
	}
	data, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(strings.TrimPrefix(out.String(), "\x1b]52;c;"), "\x07"))
	if err != nil || !strings.HasSuffix(string(data), "\nfull.example:443\t1 B/s\t2 B/s\tproxy\t↑1 KiB ↓2 KiB\ttcp\ttun") {
		t.Fatal(string(data), err)
	}
}
