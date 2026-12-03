//go:build linux

package main

import (
	"bytes"
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/erikgeiser/promptkit"
	"github.com/erikgeiser/promptkit/selection"
	"github.com/erikgeiser/promptkit/textinput"
	"github.com/flowersauce/sing-box-manager/internal/manager"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
)

func TestConfirmationColors(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.ANSI))}
	if got, want := ui.completed("已绑定", "core"), "\x1b[32m✓\x1b[0m \x1b[2m已绑定\x1b[0m  core"; got != want {
		t.Fatalf("terminal confirmation %q, want %q", got, want)
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("CLICOLOR_FORCE", "1")
	f, err := os.CreateTemp(t.TempDir(), "redirect")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	plain := terminalDisplay(f)
	if got, want := plain.completed("已绑定", "core"), "✓ 已绑定  core"; got != want {
		t.Fatalf("redirected confirmation %q, want %q", got, want)
	}
}

func TestSelectionFooterAndCancellation(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	m := selection.NewModel(ui.selectPrompt("选择绑定目标", []string{"系统服务", "当前用户服务"}))
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	want := "? 选择绑定目标\n  系统服务\n❯ 当前用户服务\n\n  ↑/↓ 移动 · Enter 确认 · Esc 取消"
	if got := strings.TrimSuffix(m.View(), "\n"); got != want {
		t.Fatalf("selection view:\n%q\nwant:\n%q", got, want)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if got := m.View(); got != "" || !errors.Is(m.Err, promptkit.ErrAborted) {
		t.Fatalf("cancel left %q, err %v", got, m.Err)
	}
}

func TestNodeSelectionShowsLatestDelays(t *testing.T) {
	nodes := []unitsetup.Node{
		{Tag: "新加坡", DelayMS: 151},
		{Tag: "东京", DelayMS: 150},
		{Tag: "洛杉矶", DelayMS: 301},
		{Tag: "香港"},
	}
	for _, tc := range []struct {
		name    string
		profile termenv.Profile
		delays  []string
	}{
		{"plain", termenv.Ascii, []string{"150 ms", "151 ms", "301 ms", "暂无记录"}},
		{"ANSI", termenv.ANSI, []string{"\x1b[32m150 ms\x1b[0m", "\x1b[33m151 ms\x1b[0m", "\x1b[31m301 ms\x1b[0m", "\x1b[2m暂无记录\x1b[0m"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			ui := display{Output: termenv.NewOutput(&out, termenv.WithProfile(tc.profile))}
			m := ui.nodePrompt("PROXY", "东京", nodes)
			m.Init()
			m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
			view := m.View()
			if !strings.Contains(view, "❯ 东京") || !strings.Contains(view, "当前") {
				t.Fatalf("missing current node: %q", view)
			}
			printNodes(ui, nodes, "东京")
			for _, delay := range tc.delays {
				if !strings.Contains(view, delay) || !strings.Contains(out.String(), delay) {
					t.Errorf("delay %q missing from prompt %q or list %q", delay, view, out.String())
				}
			}
			if tc.profile == termenv.Ascii && strings.Contains(view+out.String(), "\x1b[") {
				t.Fatalf("unexpected color in plain output: %q %q", view, out.String())
			}
			m.Update(tea.KeyMsg{Type: tea.KeyDown})
			m.Update(tea.KeyMsg{Type: tea.KeyEnter})
			if got, err := m.Value(); err != nil || got != "新加坡" {
				t.Fatalf("selected %q with error %v", got, err)
			}
		})
	}
}

func TestTextPromptKeepsOnlyConfirmedAnswer(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	m := textinput.NewModel(ui.textPrompt("配置文件或目录", "config.json"))
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	lines := strings.Split(strings.TrimSuffix(m.View(), "\n"), "\n")
	if len(lines) != 4 || lines[0] != "? 配置文件或目录" ||
		!strings.Contains(lines[1], "config.json") || lines[2] != "" || lines[3] != "  Enter 确认 · Esc 取消" {
		t.Fatalf("input view: %q", lines)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got, want := m.View(), "✓ 配置文件或目录  config.json\n"; got != want {
		t.Fatalf("confirmed view %q, want %q", got, want)
	}
}

func TestStatusDisplay(t *testing.T) {
	s := manager.Status{
		Target: &manager.Binding{Kind: "systemd", Unit: "sing-box.service", Scope: "system"},
		State:  "running", SubState: "running", PID: 1455, ExecStart: "/usr/bin/sing-box run",
	}
	var out bytes.Buffer
	ui := display{Output: termenv.NewOutput(&out, termenv.WithProfile(termenv.Ascii))}
	ui.status(s)
	want := "状态      运行中 (PID 1455)\n目标      sing-box.service（系统服务）\n启动命令  /usr/bin/sing-box run\n"
	if got := out.String(); got != want {
		t.Fatalf("status %q, want %q", got, want)
	}
	for _, tc := range []struct{ state, sub, want string }{
		{"active", "exited", "服务已激活 [exited]"},
		{"deactivating", "stop-sigterm", "正在停止 [stop-sigterm]"},
		{"stopped", "dead", "已停止"},
	} {
		out.Reset()
		s.State, s.SubState, s.PID = tc.state, tc.sub, 0
		ui.status(s)
		if !strings.Contains(out.String(), "状态      "+tc.want+"\n") {
			t.Errorf("%s/%s: %q", tc.state, tc.sub, out.String())
		}
	}
}

func TestFilterNarrowTerminal(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	tag := "Singapore-" + strings.Repeat("很长", 12)
	m := ui.nodePrompt("PROXY", tag, []unitsetup.Node{{Tag: tag, DelayMS: 120}, {Tag: "Tokyo"}})
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 32, Height: 16})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("sINg")})
	v := m.View()
	if strings.Contains(v, "Tokyo") || !strings.Contains(v, "120 ms") || !strings.Contains(v, "当前") || !strings.Contains(v, "…") {
		t.Fatal(v)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got, err := m.Value(); err != nil || got != tag {
		t.Fatal(got, err)
	}
}

func TestInvalidLinkRemainsEditable(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	m := textinput.NewModel(ui.linkPrompt())
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("bad-link")})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if v := m.View(); !strings.Contains(v, "bad-link") || !strings.Contains(v, "需要有效") || strings.Contains(v, "✓") {
		t.Fatal(v)
	}
}

func TestProfileRestartWarning(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	current := strings.Repeat("旧方案", 18)
	target := strings.Repeat("新方案", 18)
	for _, action := range []string{"select", "update"} {
		for _, width := range []int{32, 80} {
			m := selection.NewModel(ui.profileRestartPrompt(action, current, target))
			m.Init()
			m.Update(tea.WindowSizeMsg{Width: width, Height: 24})
			view := m.View()
			if !strings.Contains(view, "\n重启服务会短暂断连。\n") || !strings.Contains(view, "❯ 取消") {
				t.Fatal(view)
			}
			if !strings.Contains(strings.ReplaceAll(view, "\n", ""), target) {
				t.Fatal("truncated target", view)
			}
		}
	}
}

func TestProxyPromptCorrection(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	m := textinput.NewModel(ui.proxyPrompt("恢复后方案的本机代理入口"))
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
	for _, invalid := range []string{"", "bad-proxy", "http://192.0.2.1:7890"} {
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(invalid)})
		m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if view := m.View(); strings.Contains(view, "✓") || !strings.Contains(view, invalid) {
			t.Fatal(view)
		}
		for range invalid {
			m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
		}
	}
	const valid = "socks5h://127.0.0.1:7890"
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(valid)})
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if got, err := m.Value(); err != nil || got != valid || !strings.Contains(m.View(), "✓") {
		t.Fatal(got, err, m.View())
	}
}

func TestStatusRecoveryAndAPIStatus(t *testing.T) {
	var out bytes.Buffer
	ui := display{Output: termenv.NewOutput(&out, termenv.WithProfile(termenv.Ascii))}
	s := manager.Status{State: "running", Management: unitsetup.ManagementDrift, ConfigEntry: "请执行 sbm init --undo --service sing-box.service 恢复"}
	ui.status(s)
	if view := out.String(); !strings.Contains(view, "运行中") || !strings.Contains(view, "需核对") || !strings.Contains(view, s.ConfigEntry) {
		t.Fatal(view)
	}
	out.Reset()
	s.Management = unitsetup.ManagementActive
	s.ConfigEntry = "/etc/sbm/active"
	ui.status(s)
	if !strings.Contains(out.String(), s.ConfigEntry) {
		t.Fatal(out.String())
	}
	out.Reset()
	s.APIStatus = groupStatus(3)
	ui.status(s)
	if view := out.String(); strings.Count(view, "原生 API") != 1 || !strings.Contains(view, "已连接（3 个出站组）") {
		t.Fatal(view)
	}
}

func TestNodePickerKeepsCursorWhileTesting(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	nodes := []unitsetup.Node{{Tag: "日本-A", Type: "vless", DelayMS: 12}, {Tag: "Singapore", Type: "direct", DelayMS: 123}}
	m := ui.nodePrompt("PROXY", nodes[0].Tag, nodes)
	m.measure = func() tea.Msg { return latencyResult{err: errors.New("测试错误")} }
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	var first, second int
	for _, line := range strings.Split(m.View(), "\n") {
		if before, _, ok := strings.Cut(line, "12 ms"); ok {
			first = runewidth.StringWidth(before)
		}
		if before, _, ok := strings.Cut(line, "123 ms"); ok {
			second = runewidth.StringWidth(before)
		}
	}
	if first == 0 || first != second || !strings.Contains(m.View(), "vless") || !strings.Contains(m.View(), "direct") {
		t.Fatal(m.View())
	}
	key := tea.KeyMsg{Type: tea.KeyCtrlT}
	_, cmd := m.Update(key)
	if cmd == nil {
		t.Fatal("missing latency request")
	}
	if _, duplicate := m.Update(key); duplicate != nil {
		t.Fatal("duplicate latency request")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m.Update(cmd())
	if tag, err := m.Value(); err != nil || tag != "Singapore" || !strings.Contains(m.View(), "测速失败") {
		t.Fatal(tag, err, m.View())
	}
	if _, retry := m.Update(key); retry == nil {
		t.Fatal("could not retry")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if !errors.Is(m.Err, promptkit.ErrAborted) {
		t.Fatal("could not cancel while measuring")
	}
}

func TestNodePickerRoundProgress(t *testing.T) {
	nodes := []unitsetup.Node{{Tag: "日本", DelayMS: 210}, {Tag: "香港", DelayMS: 450}}
	for _, profile := range []termenv.Profile{termenv.Ascii, termenv.ANSI} {
		ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(profile))}
		m := ui.nodePrompt("PROXY", "日本", nodes)
		m.Init()
		m.Update(tea.WindowSizeMsg{Width: 64, Height: 20})
		view := m.View()
		if !utf8.ValidString(view) || !strings.Contains(view, "输入关键词") {
			t.Fatalf("invalid placeholder %q", view)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
		pending := m.View()
		if strings.Count(pending, "…") != 2 || strings.Contains(pending, " ms") {
			t.Fatal(pending)
		}
		m.Update(latencyChanges{{Tag: "日本", DelayMS: 105}})
		partial := m.View()
		if strings.Count(partial, "…") != 1 || !strings.Contains(partial, "105 ms") || strings.Contains(partial, "450 ms") {
			t.Fatal(partial)
		}
		m.Update(latencyResult{})
		final := m.View()
		if !strings.Contains(final, "未确认") || strings.Contains(final, "450 ms") || !strings.Contains(final, "105 ms") || strings.Contains(final, "已刷新") {
			t.Fatal(final)
		}
		m.Update(tea.KeyMsg{Type: tea.KeyCtrlT})
		if v := m.View(); strings.Contains(v, " ms") || strings.Contains(v, "未确认") || strings.Count(v, "…") != 2 {
			t.Fatal(v)
		}
	}
}

func TestPickerFilterAndFocusedRow(t *testing.T) {
	nodes := []unitsetup.Node{{Tag: "HK", Type: "vless", DelayMS: 500}, {Tag: "香港-备用的长节点名称", Type: "direct", DelayMS: 120}}
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.ANSI))}
	m := ui.nodePrompt("PROXY", "HK", nodes)
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	view := m.View()
	if !strings.Contains(view, "\n: "+ui.muted("输入关键词")+"\n") || strings.Contains(view, "\x1b[7m") {
		t.Fatal(view)
	}
	prefix := "❯ " + runewidth.FillRight("HK", runewidth.StringWidth(nodes[1].Tag)) + "  " + runewidth.FillRight("vless", 6) + "  "
	line := ui.color(prefix, green) + ui.color("500 ms", red) + ui.color("  当前", green)
	if !strings.Contains(view, line) {
		t.Fatalf("unexpected focused row styling: %q", view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("香")})
	if view = m.View(); !strings.Contains(view, "\n: 香\n") || strings.Contains(view, "HK") || strings.Contains(view, "输入关键词") {
		t.Fatal(view)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyBackspace})
	if !strings.Contains(m.View(), "\n: "+ui.muted("输入关键词")+"\n") {
		t.Fatal(m.View())
	}
}

// The terminal's cell width for the middle dot is independent of the UI locale.
func TestMixedOutboundColumns(t *testing.T) {
	nodes := []unitsetup.Node{
		{Tag: "订阅 · COCODUCK", Type: "selector", DelayMS: 328},
		{Tag: "direct", Type: "direct"},
	}
	terminal := runewidth.Condition{EastAsianWidth: os.Getenv("RUNEWIDTH_EASTASIAN") == "1", StrictEmojiNeutral: true}
	typeColumn := 2 + terminal.StringWidth(nodes[0].Tag) + 2
	delayColumn := typeColumn + len("selector") + 2
	var out bytes.Buffer
	ui := display{Output: termenv.NewOutput(&out, termenv.WithProfile(termenv.Ascii))}
	m := ui.nodePrompt("PROXY", nodes[0].Tag, nodes)
	m.Init()
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	printNodes(ui, nodes, nodes[0].Tag)
	for _, view := range []string{m.View(), out.String()} {
		for _, n := range nodes {
			found := false
			for _, line := range strings.Split(view, "\n") {
				if !strings.Contains(line, n.Tag) {
					continue
				}
				kindAt := strings.LastIndex(line, n.Type)
				delayAt := strings.LastIndex(line, delayText(n.DelayMS))
				if kindAt < 0 || delayAt < 0 || terminal.StringWidth(line[:kindAt]) != typeColumn || terminal.StringWidth(line[:delayAt]) != delayColumn {
					t.Fatalf("expected type at %d and delay at %d: %q", typeColumn, delayColumn, line)
				}
				found = true
			}
			if !found {
				t.Fatalf("missing row for %q: %q", n.Tag, view)
			}
		}
	}
}

func TestStatusSelectionPaths(t *testing.T) {
	groups := []unitsetup.Group{
		{Tag: "订阅", Selected: "日本 1"}, {Tag: "PROXY", Selected: "订阅"},
		{Tag: "MEDIA", Selected: "订阅"}, {Tag: "OTHER", Selected: "direct"},
	}
	s := nodeSelection(groups)
	if !s.Available || !reflect.DeepEqual(s.Paths, [][]string{{"PROXY", "订阅", "日本 1"}, {"MEDIA", "订阅", "日本 1"}, {"OTHER", "direct"}}) {
		t.Fatal(s)
	}
	for _, invalid := range [][]unitsetup.Group{
		{{Tag: "A", Selected: "A"}},
		{{Tag: "A", Selected: "B"}, {Tag: "B", Selected: "B"}},
	} {
		if nodeSelection(invalid).Available {
			t.Fatal(invalid)
		}
	}
	if empty := nodeSelection(nil); !empty.Available || len(empty.Paths) != 0 {
		t.Fatal(empty)
	}
}
