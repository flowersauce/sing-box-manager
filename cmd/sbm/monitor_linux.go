package main

import (
	"cmp"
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
	"golang.org/x/term"
)

func rateValue(rate string) float64 {
	var sum float64
	for _, part := range strings.Split(strings.TrimPrefix(rate, "↑"), "↓") {
		value, _ := bytesPerSecond(strings.TrimSpace(part))
		sum += value
	}
	return sum
}

func connectionLines(rows []unitsetup.Connection, width int) []string {
	if len(rows) == 0 {
		return []string{i18n.T("connection.empty")}
	}
	// The one-shot query has no rate sample. Keep the remaining watch columns in order.
	static := func(fields []string) []string { return append(fields[:1], fields[3:]...) }
	header := static(connectionHeader())
	table := [][]string{header}
	for _, r := range rows {
		table = append(table, static(connectionFields(r)))
	}
	widths := make([]int, len(header))
	for _, r := range table {
		for j, cell := range r {
			widths[j] = max(widths[j], runewidth.StringWidth(cell))
		}
	}
	if width > 0 {
		for j := range widths {
			widths[j] = min(widths[j], max(12, width/3))
		}
	}
	var lines []string
	for index, r := range table {
		var cells []string
		for j, cell := range r {
			cells = append(cells, runewidth.FillRight(runewidth.Truncate(cell, widths[j], "…"), widths[j]))
		}
		lines = append(lines, strings.TrimRight(strings.Join(cells, "  "), " "))
		if index == 0 {
			span := 2 * (len(widths) - 1)
			for _, w := range widths {
				span += w
			}
			if width > 0 {
				span = min(span, width)
			}
			lines = append(lines, strings.Repeat("─", span/runewidth.StringWidth("─")))
		}
	}
	return lines
}

type statusSample struct {
	Profile string                `json:"profile"`
	Nodes   manager.NodeSelection `json:"current_nodes"`
	Traffic unitsetup.Traffic     `json:"traffic"`
}

func (s *statusSample) contextLines() []string {
	lines := []string{i18n.T("profile.active") + "  " + s.Profile}
	for _, path := range s.Nodes.Paths {
		lines = append(lines, i18n.T("status.current.nodes")+"  "+strings.Join(path, " → "))
	}
	return lines
}

type monitorSample struct {
	status *statusSample
	rows   []unitsetup.Connection
}

type monitorSource struct {
	store   manager.Store
	name    string
	client  *unitsetup.GroupsClient
	profile string
	refresh time.Time
}

func (s *monitorSource) sample(ctx context.Context, rates bool) (monitorSample, error) {
	var sample monitorSample
	if s.client == nil || time.Now().After(s.refresh) {
		b, err := s.store.Binding()
		if err != nil {
			return sample, err
		}
		if b == nil {
			return sample, errors.New(i18n.T("init.required"))
		}
		env := unitsetup.System()
		p, active, err := env.ManagedEntry(ctx, b.Unit)
		if err != nil {
			return sample, err
		}
		if !p.Installed {
			return sample, errors.New(i18n.T("init.required"))
		}
		if !p.Running {
			return sample, errors.New(i18n.T("groups.service.stopped"))
		}
		s.client, err = env.ClientForPlan(ctx, p)
		if err != nil {
			return sample, err
		}
		s.profile = active
		s.refresh = time.Now().Add(5 * time.Second)
	}
	if s.name == "status" {
		traffic, err := s.client.Traffic(ctx)
		if err != nil {
			return sample, err
		}
		groups, err := s.client.Summaries(ctx)
		if err != nil {
			return sample, err
		}
		sample.status = &statusSample{s.profile, nodeSelection(groups), traffic}
		return sample, nil
	}
	rows, err := s.client.Connections(ctx, rates)
	if rates {
		slices.SortStableFunc(rows, func(a, b unitsetup.Connection) int { return cmp.Compare(rateValue(b.Rate), rateValue(a.Rate)) })
	}
	for i := range rows {
		rows[i].Total = iecTrafficText(rows[i].Total)
		rows[i].Rate = iecTrafficText(rows[i].Rate)
	}
	sample.rows = rows
	return sample, err
}

const monitorInterval = 200 * time.Millisecond

func monitor(ctx context.Context, store manager.Store, opt options, name string, watch bool) error {
	source := monitorSource{store: store, name: name}
	if watch && !opt.json {
		if !term.IsTerminal(int(os.Stdout.Fd())) || os.Getenv("TERM") == "dumb" {
			return errors.New(i18n.T("watch.tty"))
		}
		return interactiveMonitor(ctx, func(ctx context.Context) (monitorSample, error) { return source.sample(ctx, true) })
	}
	for ctx.Err() == nil {
		sample, err := source.sample(ctx, watch)
		if err != nil {
			return err
		}
		if opt.json {
			var value any = sample.rows
			if sample.status != nil {
				status := *sample.status
				status.Traffic.Uplink = iecTrafficText(status.Traffic.Uplink)
				status.Traffic.Downlink = iecTrafficText(status.Traffic.Downlink)
				value = status
			}
			if err := json.NewEncoder(os.Stdout).Encode(value); err != nil {
				return err
			}
		} else {
			width, _, _ := term.GetSize(int(os.Stdout.Fd()))
			for _, line := range connectionLines(sample.rows, width) {
				fmt.Println(watchText(line, width))
			}
		}
		if !watch {
			break
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(monitorInterval):
		}
	}
	return nil
}
