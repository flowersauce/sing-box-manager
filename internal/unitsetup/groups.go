//go:build linux

package unitsetup

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

type Node struct {
	Tag     string `json:"tag"`
	Type    string `json:"type"`
	DelayMS int    `json:"delay_ms,omitempty"` // Zero means the native CLI has no reading.
}
type Group struct {
	Tag      string `json:"tag"`
	Type     string `json:"type"`
	Selected string `json:"selected"`
	Nodes    []Node `json:"nodes"`
}

// GroupsClient talks to the native API for one inspected system service.
type GroupsClient struct {
	binary, endpoint, key string
}

func (e Environment) GroupsClient(ctx context.Context, unit string) (*GroupsClient, error) {
	p, err := e.Inspect(ctx, Request{Unit: unit})
	if err != nil {
		return nil, err
	}
	if !p.Installed {
		return nil, errors.New(i18n.T("groups.setup.required"))
	}
	if !p.Running {
		return nil, errors.New(i18n.T("groups.service.stopped"))
	}
	return e.ClientForPlan(ctx, p)
}

func (e Environment) ClientForPlan(ctx context.Context, p Plan) (*GroupsClient, error) {
	endpoint, key, err := e.credentials(ctx, p, true)
	if err != nil {
		return nil, err
	}
	return &GroupsClient{strings.Fields(p.Command)[0], endpoint, key}, nil
}

// CurrentGroups reuses the plan inspected for the status display.
func (e Environment) CurrentGroups(ctx context.Context, p Plan) ([]Group, error) {
	client, err := e.ClientForPlan(ctx, p)
	if err != nil {
		return nil, err
	}
	return client.Summaries(ctx)
}

func (c *GroupsClient) Summaries(ctx context.Context) ([]Group, error) {
	list, err := groupQuery(ctx, c.binary, c.endpoint, c.key, "list")
	if err != nil {
		return nil, err
	}
	groups := []Group{}
	if list == "" {
		return groups, nil
	}
	for _, line := range strings.Split(list, "\n") {
		f := strings.Split(line, "\t")
		if len(f) != 3 {
			return nil, errors.New(i18n.T("groups.parse"))
		}
		groups = append(groups, Group{Tag: f[0], Type: f[1], Selected: f[2]})
	}
	return groups, nil
}

func (c *GroupsClient) Members(ctx context.Context, group string) ([]Node, error) {
	details, err := groupQuery(ctx, c.binary, c.endpoint, c.key, "show", "--", group)
	if err != nil {
		return nil, err
	}
	nodes := []Node{}
	for _, row := range strings.Split(details, "\n") {
		cols := strings.Split(row, "\t")
		if len(cols) == 1 {
			continue // The group summary precedes the tab-separated member rows.
		}
		if len(cols) != 3 {
			return nil, errors.New(i18n.T("groups.nodes.parse"))
		}
		node := Node{Tag: cols[0], Type: cols[1]}
		if cols[2] != "-" {
			number, ok := strings.CutSuffix(cols[2], " ms")
			ms, err := strconv.Atoi(number)
			if !ok || err != nil || ms <= 0 {
				return nil, fmt.Errorf(i18n.T("groups.latency.parse"), node.Tag, cols[2])
			}
			node.DelayMS = ms
		}
		nodes = append(nodes, node)
	}
	return nodes, nil
}

type LatencyReport struct {
	Group          string `json:"group"`
	HistoryChanged bool   `json:"history_changed"`
	Nodes          []Node `json:"nodes"`
}

// TestLatency starts one native URL test. The CLI exposes the latest readings
// without timestamps or a completion event, so identical results are ambiguous.
func (c *GroupsClient) TestLatency(ctx context.Context, group string, wait time.Duration) (LatencyReport, error) {
	return c.WatchLatency(ctx, group, wait, nil)
}

// WatchLatency reports changed readings during the same test and polling loop.
// Compare against a fresh pre-request snapshot, not the picker's older view.
func (c *GroupsClient) WatchLatency(ctx context.Context, group string, wait time.Duration, onChange func([]Node)) (LatencyReport, error) {
	if _, err := c.group(ctx, group); err != nil {
		return LatencyReport{}, err
	}
	before, err := c.Members(ctx, group)
	if err != nil {
		return LatencyReport{}, fmt.Errorf(i18n.T("groups.read.failed"), group, err)
	}
	if len(before) == 0 {
		return LatencyReport{}, fmt.Errorf(i18n.T("groups.no.test.nodes"), group)
	}
	if _, err := groupQuery(ctx, c.binary, c.endpoint, c.key, "urltest", "--", group); err != nil {
		return LatencyReport{}, fmt.Errorf(i18n.T("groups.test.failed"), err)
	}
	report := LatencyReport{Group: group, Nodes: before}
	if wait == 0 {
		return report, ctx.Err()
	}
	last := make(map[string]int, len(before))
	pending := make(map[string]bool, len(before))
	for _, node := range before {
		last[node.Tag] = node.DelayMS
		pending[node.Tag] = true
	}
	timer, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-timer.Done():
			return report, ctx.Err()
		case <-ticker.C:
			nodes, err := c.Members(timer, group)
			if err != nil {
				if timer.Err() != nil {
					return report, ctx.Err()
				}
				return report, fmt.Errorf(i18n.T("groups.test.read"), err)
			}
			report.Nodes = nodes
			var changed []Node
			for _, node := range nodes {
				if delay, ok := last[node.Tag]; ok && delay != node.DelayMS {
					last[node.Tag] = node.DelayMS
					if onChange != nil {
						changed = append(changed, node)
					}
					report.HistoryChanged = true
					delete(pending, node.Tag)
				}
			}
			if len(changed) > 0 {
				onChange(changed)
			}
			if len(pending) == 0 {
				return report, ctx.Err()
			}
		}
	}
}

func (c *GroupsClient) List(ctx context.Context) ([]Group, error) {
	groups, err := c.Summaries(ctx)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		groups[i].Nodes, err = c.Members(ctx, groups[i].Tag)
		if err != nil {
			return nil, err
		}
	}
	return groups, nil
}

type Selection struct {
	Group    string `json:"group"`
	Previous string `json:"previous"`
	Selected string `json:"selected"`
}

func (c *GroupsClient) group(ctx context.Context, tag string) (Group, error) {
	groups, err := c.Summaries(ctx)
	if err != nil {
		return Group{}, err
	}
	for _, g := range groups {
		if g.Tag == tag {
			return g, nil
		}
	}
	return Group{}, fmt.Errorf(i18n.T("groups.missing"), tag)
}

func (c *GroupsClient) Select(ctx context.Context, group, node string) (Selection, error) {
	g, err := c.group(ctx, group)
	if err != nil {
		return Selection{}, err
	}
	if g.Type != "selector" {
		return Selection{}, fmt.Errorf(i18n.T("groups.not.selector"), group, g.Type)
	}
	result := Selection{Group: group, Previous: g.Selected, Selected: node}
	if node == g.Selected {
		return result, nil
	}
	members, err := c.Members(ctx, group)
	if err != nil {
		return Selection{}, err
	}
	if !slices.ContainsFunc(members, func(n Node) bool { return n.Tag == node }) {
		return Selection{}, fmt.Errorf(i18n.T("groups.node.missing"), group, node)
	}
	if _, err := groupQuery(ctx, c.binary, c.endpoint, c.key, "select", "--", group, node); err != nil {
		return Selection{}, fmt.Errorf(i18n.T("groups.select.failed"), err)
	}
	current, err := c.group(ctx, group)
	if err != nil {
		return Selection{}, fmt.Errorf(i18n.T("groups.select.read"), err)
	}
	if current.Selected != node {
		return Selection{}, fmt.Errorf(i18n.T("groups.select.unexpected"), current.Selected, node)
	}
	return result, nil
}
