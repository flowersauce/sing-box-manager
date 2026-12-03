//go:build linux

package main

import (
	"fmt"
	"github.com/flowersauce/sing-box-manager/internal/i18n"

	"context"
	"slices"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/erikgeiser/promptkit/selection"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
)

// Keep the selection model alive when measurements arrive so its filter,
// cursor and page remain exactly where the user left them.
type nodePicker struct {
	*selection.Model[string]
	nodes     map[string]unitsetup.Node
	columns   nodeColumns
	measure   tea.Cmd
	measuring bool
	testError string
	pending   map[string]bool
}

type latencyResult struct {
	err error
}

type latencyChanges []unitsetup.Node

const unconfirmedDelay = "node.unconfirmed"

func (d display) nodePrompt(group, current string, members []unitsetup.Node) *nodePicker {
	tags := make([]string, 0, len(members))
	m := &nodePicker{nodes: make(map[string]unitsetup.Node, len(members))}
	for _, node := range members {
		tags = append(tags, node.Tag)
		m.nodes[node.Tag] = node
		m.columns.include(node)
	}
	if i := slices.Index(tags, current); i > 0 {
		copy(tags[1:i+1], tags[:i])
		tags[0] = current
	}
	p := d.selectPrompt(fmt.Sprintf(i18n.T("node.choose.node"), group), tags)
	// Read the query from promptkit's filter so pasting, deletion and cursor
	// movement are still handled by the same editor that matches the rows.
	var query string
	p.Filter = func(value string, choice *selection.Choice[string]) bool {
		query = value
		return selection.FilterContainsCaseInsensitive(value, choice)
	}
	p.ExtendedTemplateFuncs["filterText"] = func(width int) string {
		if query == "" {
			return d.muted(i18n.T("node.filter.placeholder"))
		}
		if excess := runewidth.StringWidth(query) + 2 - width; width > 3 && excess > 0 {
			return runewidth.TruncateLeft(query, excess+1, "…")
		}
		return query
	}
	p.ExtendedTemplateFuncs["row"] = func(tag string, focused bool, width int) string {
		marker := " "
		if focused {
			marker = "❯"
		}
		label := ""
		if m.pending[tag] {
			label = i18n.T(unconfirmedDelay)
			if m.measuring {
				label = "…"
			}
		}
		return d.nodeRow(marker, m.nodes[tag], m.columns.fit(width), focused, tag == current, label)
	}
	p.ExtendedTemplateFuncs["testError"] = func() string { return m.testError }
	p.Template = `{{question "?"}} {{.Prompt}}
: {{filterText .TerminalWidth}}
{{range $i,$choice:=.Choices}}{{row $choice.String (eq $i $.SelectedIndex) $.TerminalWidth}}
{{else}}  {{tr "node.no.match"}}
{{end}}{{with testError}}  {{.}}
{{end}}
{{if and (gt .TerminalWidth 0) (lt .TerminalWidth 55)}}{{hint (tr "hint.test.move")}}
{{hint (tr "hint.confirm")}}{{else}}{{hint (tr "hint.node")}}{{end}}`
	m.Model = selection.NewModel(p)
	return m
}

func (m *nodePicker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case tea.KeyMsg:
		if v.Type == tea.KeyCtrlT {
			if m.measuring {
				return m, nil
			}
			m.measuring = true
			m.testError = ""
			m.pending = make(map[string]bool, len(m.nodes))
			for tag := range m.nodes {
				m.pending[tag] = true
			}
			m.columns.delay = max(m.columns.delay, runewidth.StringWidth(i18n.T(unconfirmedDelay)))
			return m, m.measure
		}
	case latencyChanges:
		for _, n := range v {
			if _, ok := m.nodes[n.Tag]; ok {
				m.nodes[n.Tag] = n
				m.columns.include(n)
				delete(m.pending, n.Tag)
			}
		}
		return m, nil
	case latencyResult:
		m.measuring = false
		if v.err != nil {
			m.testError = fmt.Sprintf(i18n.T("node.test.failed"), v.err)
		}
		return m, nil
	}
	_, cmd := m.Model.Update(msg)
	return m, cmd
}

func (m *nodePicker) run(ctx context.Context, test func(context.Context, func([]unitsetup.Node)) error) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	program := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(m.Input), tea.WithOutput(m.Output))
	m.measure = func() tea.Msg {
		err := test(ctx, func(nodes []unitsetup.Node) { program.Send(latencyChanges(nodes)) })
		return latencyResult{err}
	}
	if _, err := program.Run(); err != nil {
		return "", err
	}
	return m.Value()
}
