//go:build linux

package main

import (
	"bytes"
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/muesli/termenv"
)

func TestLogoFrames(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}

	for elapsed := time.Duration(0); elapsed <= logoDuration; elapsed += 10 * time.Millisecond {
		rows := strings.Split(logoFrame(ui, elapsed), "\n")
		for y, row := range rows[:len(logoTiles)+1] {
			if len([]rune(row)) != faceWidth+2 {
				t.Fatalf("width changed at %v", elapsed)
			}
			if elapsed == 0 && strings.TrimSpace(row) != "" {
				t.Fatalf("frame %v row %d: %q", elapsed, y, row)
			}
			if elapsed == logoDuration && y < len(logoTiles) {
				for x, r := range []rune(row)[:faceWidth] {
					if (r == '█') != (logoTiles[y][x] != ' ') {
						t.Fatalf("incorrect face at %d,%d", x, y)
					}
				}
			}
		}
		if rows[len(logoTiles)+1] != "" {
			t.Fatal("missing logo margin")
		}
	}
}
func TestLogoFinishesOnFirstKey(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	m := &logoModel{ui: ui}
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	if m.elapsed != logoDuration {
		t.Fatal("animation continued after input")
	}
	if _, cmd := m.Update(logoTick(time.Now())); cmd != nil {
		t.Fatal("stale tick scheduled a redraw")
	}
	_, cmd := m.Update(inspection{result: "完成"})
	if cmd == nil {
		t.Fatal("inspection should finish immediately after a keypress")
	}
}

// Exercise Bubble Tea's renderer as well as the model: a check completing on
// the very first frame must still produce multiple distinct visible frames.
func TestFastInspectionRendersAnimation(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	var out bytes.Buffer
	m := &logoModel{ui: ui, work: func() tea.Msg { return inspection{result: "验证完成\n"} }}
	if _, err := tea.NewProgram(m, tea.WithOutput(&out), tea.WithInput(nil)).Run(); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "验证完成") < 1 || strings.Count(out.String(), "█") <= len(landingOrder)*4 {
		t.Fatal("fast verification only rendered the completed logo")
	}
	if m.elapsed < logoDuration {
		t.Fatal("animation quit early")
	}
}

func TestLogoUsesTerminalForeground(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.ANSI))}
	art := func(elapsed time.Duration) string { return strings.SplitN(logoFrame(ui, elapsed), "\n\n", 2)[0] }
	if strings.Contains(art(logoDuration/2), "\x1b[") {
		t.Fatal("falling pieces override the terminal foreground")
	}
	final := art(logoDuration)
	if strings.Contains(final, "\x1b[") || !strings.Contains(final, "┘") {
		t.Fatal("expected a monochrome outlined logo")
	}
}
