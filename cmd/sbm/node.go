//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
)

const selectUsage = "sbm sing-box node select [--group GROUP] [--node NODE] [--json] [--no-input]"
const testUsage = "sbm sing-box node test [--group GROUP] [--wait DURATION] [--json] [--no-input]"
const defaultLatencyWait = 20 * time.Second

func boundGroups(ctx context.Context, store manager.Store) (*unitsetup.GroupsClient, error) {
	b, err := store.Binding()
	if err != nil {
		return nil, err
	}
	if b == nil {
		return nil, errors.New(i18n.T("init.required"))
	}
	return unitsetup.System().GroupsClient(ctx, b.Unit)
}

func listNodes(ctx context.Context, client *unitsetup.GroupsClient, opt options) error {
	groups, err := client.List(ctx)
	if err != nil {
		return err
	}
	if opt.json {
		return json.NewEncoder(os.Stdout).Encode(groups)
	}
	if len(groups) == 0 {
		fmt.Println(i18n.T("node.groups.empty"))
	}
	for i, g := range groups {
		if i > 0 {
			fmt.Println()
		}
		fmt.Println(opt.out.focus(g.Tag), opt.out.muted(g.Type))
		printNodes(opt.out, g.Nodes, g.Selected)
	}
	return nil
}

type nodeColumns struct {
	name, kind, delay int
}

func (c *nodeColumns) include(n unitsetup.Node) {
	c.name = max(c.name, runewidth.StringWidth(n.Tag))
	c.kind = max(c.kind, runewidth.StringWidth(n.Type))
	c.delay = max(c.delay, runewidth.StringWidth(delayText(n.DelayMS)))
}

// Leave space for the cursor, delay and current-node label in a narrow picker.
func (c nodeColumns) fit(width int) nodeColumns {
	if width <= 0 {
		return c
	}
	room := width - 2 - 2 - c.delay - 2 - runewidth.StringWidth(i18n.T("node.current"))
	if room-c.kind-2 < min(8, c.name) {
		c.kind = 0
	}
	if c.kind > 0 {
		room -= c.kind + 2
	}
	c.name = min(c.name, max(1, room))
	return c
}

func (d display) nodeRow(marker string, n unitsetup.Node, c nodeColumns, focused, current bool, delayLabel string) string {
	name := runewidth.Truncate(n.Tag, c.name, "…")
	prefix := marker + " " + runewidth.FillRight(name, c.name)
	kind := ""
	if c.kind > 0 {
		kind = runewidth.FillRight(n.Type, c.kind) + "  "
	}
	hasReading := delayLabel == "" && n.DelayMS > 0
	if delayLabel == "" {
		delayLabel = delayText(n.DelayMS)
	}
	delay := d.String(delayLabel)
	if hasReading {
		delay = delay.Foreground(delayColor(n.DelayMS))
	} else {
		delay = delay.Faint()
	}
	suffix := ""
	if current {
		suffix = strings.Repeat(" ", c.delay-runewidth.StringWidth(delayLabel)+2) + i18n.T("node.current")
	}
	row := prefix + "  "
	if focused {
		row = d.color(row+kind, green)
	} else if kind != "" {
		row += d.muted(kind)
	}
	row += delay.String()
	if suffix != "" {
		if focused {
			row += d.color(suffix, green)
		} else {
			row += d.muted(suffix)
		}
	}
	return row
}

func printNodes(out display, nodes []unitsetup.Node, selected string) {
	var columns nodeColumns
	for _, n := range nodes {
		columns.include(n)
	}
	for _, n := range nodes {
		marker := " "
		if n.Tag == selected {
			marker = out.color("✓", green)
		}
		fmt.Fprintln(out, out.nodeRow(marker, n, columns, false, false, ""))
	}
}

func delayText(ms int) string {
	if ms <= 0 {
		return i18n.T("node.no.reading")
	}
	return fmt.Sprintf("%d ms", ms)
}
func delayColor(ms int) termenv.Color {
	switch {
	case ms > 300:
		return red
	case ms > 150:
		return yellow
	default:
		return green
	}
}

func chooseNodeGroup(ui display, names []string) (string, error) {
	question := i18n.T("node.choose.group")
	group, err := ui.selectPrompt(question, names).RunPrompt()
	if err == nil {
		fmt.Fprintln(ui, ui.completed(question, group))
	}
	return group, err
}

func testNodes(ctx context.Context, client *unitsetup.GroupsClient, opt options, group string, wait time.Duration) error {
	if group == "" {
		groups, err := client.Summaries(ctx)
		if err != nil {
			return err
		}
		if len(groups) == 0 {
			return errors.New(i18n.T("node.no.test.group"))
		}
		names := make([]string, 0, len(groups))
		for _, g := range groups {
			names = append(names, g.Tag)
		}
		group, err = chooseNodeGroup(opt.prompt, names)
		if err != nil {
			return err
		}
	}
	if opt.interactive() && wait > 0 {
		fmt.Fprintf(opt.prompt, i18n.T("node.measuring"), group, wait)
	}
	report, err := client.TestLatency(ctx, group, wait)
	if err != nil {
		return err
	}
	if opt.json {
		return json.NewEncoder(os.Stdout).Encode(report)
	}
	fmt.Fprintln(opt.out, opt.out.focus(group), opt.out.muted(i18n.T("node.latest")))
	printNodes(opt.out, report.Nodes, "")
	if wait == 0 {
		fmt.Fprintln(opt.out, opt.out.muted(i18n.T("node.requested")))
	} else if !report.HistoryChanged {
		fmt.Fprintln(opt.out, opt.out.muted(i18n.T("node.no.change")))
	}
	return nil
}

func selectNode(ctx context.Context, client *unitsetup.GroupsClient, opt options, group, node string) error {
	if group == "" || node == "" {
		groups, err := client.Summaries(ctx)
		if err != nil {
			return err
		}
		var selectors []string
		currentByGroup := make(map[string]string)
		for _, g := range groups {
			if g.Type == "selector" {
				selectors = append(selectors, g.Tag)
				currentByGroup[g.Tag] = g.Selected
			}
		}
		if len(selectors) == 0 {
			return errors.New(i18n.T("node.no.selector"))
		}
		if group == "" {
			group, err = chooseNodeGroup(opt.prompt, selectors)
			if err != nil {
				return err
			}
		} else if !slices.Contains(selectors, group) {
			return fmt.Errorf(i18n.T("node.selector.missing"), group)
		}
		if node == "" {
			current := currentByGroup[group]
			members, err := client.Members(ctx, group)
			if err != nil {
				return err
			}
			if len(members) == 0 {
				return fmt.Errorf(i18n.T("node.empty.group"), group)
			}
			node, err = opt.prompt.nodePrompt(group, current, members).run(ctx, func(ctx context.Context, publish func([]unitsetup.Node)) error {
				_, err := client.WatchLatency(ctx, group, defaultLatencyWait, publish)
				return err
			})
			if err != nil {
				return err
			}
		}
	}
	result, err := client.Select(ctx, group, node)
	if err != nil {
		return err
	}
	if opt.json {
		return json.NewEncoder(os.Stdout).Encode(result)
	}
	if result.Previous == result.Selected {
		fmt.Fprintln(opt.out, opt.out.completed(fmt.Sprintf(i18n.T("node.already.selected"), group), node))
	} else {
		fmt.Fprintln(opt.out, opt.out.completed(fmt.Sprintf(i18n.T("node.switched"), group), result.Previous+" → "+node))
	}
	return nil
}

// Summaries describe the selected edges, not the routing rules. Start at each
// independent group and preserve API order and any shared downstream groups.
func nodeSelection(groups []unitsetup.Group) manager.NodeSelection {
	next := make(map[string]string, len(groups))
	selected := make(map[string]bool, len(groups))
	for _, g := range groups {
		if _, exists := next[g.Tag]; exists || g.Tag == "" || g.Selected == "" {
			return manager.NodeSelection{}
		}
		next[g.Tag] = g.Selected
		selected[g.Selected] = true
	}
	result := manager.NodeSelection{Available: true}
	visited := make(map[string]bool, len(groups))
	for _, g := range groups {
		if selected[g.Tag] {
			continue
		}
		path := []string{g.Tag}
		seen := make(map[string]bool)
		for tag := g.Tag; next[tag] != ""; tag = next[tag] {
			if seen[tag] {
				return manager.NodeSelection{}
			}
			seen[tag], visited[tag] = true, true
			path = append(path, next[tag])
		}
		result.Paths = append(result.Paths, path)
	}
	// A disconnected cycle has no root and cannot describe a selected node.
	if len(visited) != len(groups) {
		return manager.NodeSelection{}
	}
	return result
}
