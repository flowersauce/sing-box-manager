package main

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
	"golang.org/x/term"
)

func rateValue(rate string) float64 {
	var sum float64
	for _, part := range strings.Split(strings.TrimPrefix(rate, "↑"), "↓") {
		part = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(part), "/s"))
		i := strings.IndexFunc(part, unicode.IsLetter)
		if i < 0 {
			continue
		}
		n, _ := strconv.ParseFloat(strings.TrimSpace(part[:i]), 64)
		for _, u := range []string{"B", "KB", "MB", "GB", "TB", "PB"} {
			if strings.EqualFold(part[i:], u) {
				sum += n
				break
			}
			n *= 1000
		}
	}
	return sum
}

func connectionLines(rows []unitsetup.Connection, watch bool) []string {
	if len(rows) == 0 {
		return []string{i18n.T("connection.empty")}
	}
	keys := []string{"conn.net", "conn.dest", "conn.in", "conn.out", "conn.total"}
	if watch {
		keys = []string{"conn.rate", "conn.dest", "conn.out", "conn.total", "conn.net", "conn.in"}
	}
	table := make([][]string, 1, len(rows)+1)
	for _, k := range keys {
		table[0] = append(table[0], i18n.T(k))
	}
	for _, r := range rows {
		cells := []string{r.Network, r.Destination, r.Inbound, r.Outbound, r.Total}
		if watch {
			rate := r.Rate
			if rate == "" {
				rate = "—"
			}
			cells = []string{rate, r.Destination, r.Outbound, r.Total, r.Network, r.Inbound}
		}
		table = append(table, cells)
	}
	widths := make([]int, len(keys))
	for _, r := range table {
		for j, cell := range r {
			widths[j] = max(widths[j], runewidth.StringWidth(cell))
		}
	}
	if width, _, err := term.GetSize(int(os.Stdout.Fd())); err == nil && width > 0 {
		// Reserve a readable leading rate and destination in the live view.
		for j := range widths {
			widths[j] = min(widths[j], max(12, width/3))
		}
	}
	var lines []string
	for _, r := range table {
		var cells []string
		for j, cell := range r {
			cells = append(cells, runewidth.FillRight(runewidth.Truncate(cell, widths[j], "…"), widths[j]))
		}
		lines = append(lines, strings.TrimRight(strings.Join(cells, "  "), " "))
	}
	return lines
}

func monitor(ctx context.Context, store manager.Store, opt options, name string, watch bool) error {
	tty := term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("TERM") != "dumb"
	if watch && !opt.json && !tty {
		return errors.New(i18n.T("watch.tty"))
	}
	var client *unitsetup.GroupsClient
	var profile string
	var refresh time.Time
	if watch && !opt.json {
		fmt.Print("\x1b[?1049h\x1b[?25l")
		defer fmt.Print("\x1b[?25h\x1b[?1049l")
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		if client == nil || time.Now().After(refresh) {
			b, err := store.Binding()
			if err != nil {
				return err
			}
			if b == nil {
				return errors.New(i18n.T("init.required"))
			}
			env := unitsetup.System()
			p, active, err := env.ManagedEntry(ctx, b.Unit)
			if err != nil {
				return err
			}
			if !p.Installed {
				return errors.New(i18n.T("init.required"))
			}
			if !p.Running {
				return errors.New(i18n.T("groups.service.stopped"))
			}
			client, err = env.ClientForPlan(ctx, p)
			if err != nil {
				return err
			}
			profile = active
			refresh = time.Now().Add(5 * time.Second)
		}
		var value any
		var lines []string
		if name == "status" {
			traffic, err := client.Traffic(ctx)
			if err != nil {
				return err
			}
			groups, err := client.Summaries(ctx)
			if err != nil {
				return err
			}
			nodes := nodeSelection(groups)
			value = struct {
				Profile string                `json:"profile"`
				Nodes   manager.NodeSelection `json:"current_nodes"`
				Traffic unitsetup.Traffic     `json:"traffic"`
			}{profile, nodes, traffic}
			lines = []string{i18n.T("profile.active") + "  " + profile}
			for _, p := range nodes.Paths {
				lines = append(lines, i18n.T("status.current.nodes")+"  "+strings.Join(p, " → "))
			}
			lines = append(lines, i18n.T("traffic.up")+"  "+traffic.Uplink, i18n.T("traffic.down")+"  "+traffic.Downlink)
		} else {
			rows, err := client.Connections(ctx, watch)
			if err != nil {
				return err
			}
			if watch {
				slices.SortStableFunc(rows, func(a, b unitsetup.Connection) int { return cmp.Compare(rateValue(b.Rate), rateValue(a.Rate)) })
			}
			value = rows
			if !opt.json {
				lines = connectionLines(rows, watch)
			}
		}
		if opt.json {
			if err := json.NewEncoder(os.Stdout).Encode(value); err != nil {
				return err
			}
		} else {
			width, height, _ := term.GetSize(int(os.Stdout.Fd()))
			if watch {
				fmt.Print("\x1b[H\x1b[2J")
				if height > 1 && len(lines) >= height {
					lines = lines[:height-1]
				}
				lines = append(lines, i18n.T("watch.exit"))
			}
			for _, line := range lines {
				line = strings.Map(func(r rune) rune {
					if unicode.IsControl(r) {
						return ' '
					}
					return r
				}, line)
				if width > 0 {
					line = runewidth.Truncate(line, width, "…")
				}
				fmt.Println(line)
			}
		}
		if !watch {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(200 * time.Millisecond):
		}
	}
}
