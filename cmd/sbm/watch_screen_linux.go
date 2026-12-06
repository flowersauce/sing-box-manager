package main

import (
	"fmt"
	"io"
	"strings"
	"unicode"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
)

// Sanitize native API text before measuring it or adding terminal styles.
func watchText(value string, width int) string {
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	if width > 0 {
		return runewidth.Truncate(value, width, "…")
	}
	return value
}

func connectionHeader() []string {
	return []string{i18n.T("conn.dest"), i18n.T("traffic.up"), i18n.T("traffic.down"), i18n.T("conn.out"), i18n.T("conn.total"), i18n.T("conn.net"), i18n.T("conn.in")}
}

func connectionFields(row unitsetup.Connection) []string {
	up, down, ok := strings.Cut(strings.TrimPrefix(row.Rate, "↑"), "↓")
	if !ok {
		up, down = "—", "—"
	}
	return []string{row.Destination, strings.TrimSpace(up), strings.TrimSpace(down), row.Outbound, row.Total, row.Network, row.Inbound}
}

func liveConnections(ui display, rows []unitsetup.Connection, width, bodyHeight int) []string {
	// Only the destination stretches. Add whole detail columns when they fit.
	const gap = "  "
	widths := []int{width}
	if width >= 30 {
		const rateWidth = 12
		widths = []int{width - 2*(rateWidth+len(gap)), rateWidth, rateWidth}
		for _, w := range []int{12, 24, 7, 12} {
			if widths[0]-w-len(gap) < 24 {
				break
			}
			widths[0] -= w + len(gap)
			widths = append(widths, w)
		}
	}
	format := func(values []string, header bool) string {
		cells := make([]string, len(widths))
		for i, w := range widths {
			cell := watchText(values[i], w)
			if i == 1 || i == 2 {
				cell = runewidth.FillLeft(cell, w)
			} else if i+1 < len(widths) {
				cell = runewidth.FillRight(cell, w)
			}
			switch {
			case header:
				cell = ui.String(cell).Bold().String()
			case i == 1 || i == 2:
				if values[i] == "—" {
					cell = ui.muted(cell)
				} else if i == 1 {
					cell = ui.color(cell, green)
				} else {
					cell = ui.color(cell, cyan)
				}
			}
			cells[i] = cell
		}
		return strings.Join(cells, gap)
	}

	header := connectionHeader()
	rule := "─"
	var lines []string
	if bodyHeight >= 2 {
		lines = append(lines, format(header, true))
	}
	if bodyHeight >= 3 {
		lines = append(lines, ui.muted(strings.Repeat(rule, width/runewidth.StringWidth(rule))))
	}
	if len(rows) == 0 {
		return append(lines, ui.muted(watchText(i18n.T("connection.empty"), width)))
	}
	for _, row := range rows[:min(len(rows), connectionPageSize(bodyHeight))] {
		values := connectionFields(row)
		lines = append(lines, format(values, false))
	}
	return lines
}

// Keep at least one data row even in very short terminals.
func watchBodyHeight(height int) int {
	if height >= 5 {
		return height - 2
	}
	return max(1, height-1)
}

func connectionPageSize(bodyHeight int) int {
	return max(1, bodyHeight-2)
}

func watchFrame(ui display, lines []string, width, height int, hint string) []string {
	frame := make([]string, height)
	copy(frame[:watchBodyHeight(height)], lines)
	if height > 1 {
		frame[height-1] = ui.muted(watchText("  "+hint, width))
	}
	return frame
}

type watchScreen struct {
	width int
	lines []string
}

func (s *watchScreen) draw(out io.Writer, frame []string, width int) error {
	resized := s.width != width || len(s.lines) != len(frame)
	var changes strings.Builder
	for i, line := range frame {
		if !resized && s.lines[i] == line {
			continue
		}
		// Position explicitly so writing the bottom row never scrolls the view.
		fmt.Fprintf(&changes, "\x1b[%d;1H\x1b[K%s", i+1, line)
	}
	if changes.Len() > 0 {
		if _, err := io.WriteString(out, changes.String()); err != nil {
			return err
		}
	}
	s.width, s.lines = width, frame
	return nil
}
