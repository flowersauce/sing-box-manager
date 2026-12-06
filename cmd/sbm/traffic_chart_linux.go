package main

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
)

type trafficReading struct {
	rate, total string
	bytes       float64
	valid       bool
}

func parseTrafficReading(raw string) trafficReading {
	rate, total, _ := strings.Cut(raw, " (")
	total = strings.TrimSuffix(total, " total)")
	value, valid := bytesPerSecond(rate)
	if rate == "" {
		rate = "—"
	}
	return trafficReading{rate: iecTrafficText(rate), total: iecTrafficText(total), bytes: value, valid: valid}
}

type trafficPoint struct {
	at         time.Time
	directions [2]trafficReading
	gap        bool
}

func recordTraffic(points []trafficPoint, now time.Time, traffic unitsetup.Traffic, gap bool) []trafficPoint {
	return append(points, trafficPoint{now, [2]trafficReading{parseTrafficReading(traffic.Uplink), parseTrafficReading(traffic.Downlink)}, gap})
}

// Each sample occupies one dot column. A blank column marks a pause or a
// sampling gap; resizing crops or reveals history without stretching samples.
func trafficColumns(points []trafficPoint, width int) ([]trafficPoint, float64) {
	columns := make([]trafficPoint, 0, min(len(points), width))
	var rates []float64
	for i := len(points) - 1; i >= 0 && len(columns) < width; i-- {
		p := points[i]
		columns = append(columns, p)
		var rate float64
		for _, r := range p.directions {
			if r.valid {
				rate = max(rate, r.bytes)
			}
		}
		if rate > 0 {
			rates = append(rates, rate)
		}
		if i > 0 && len(columns) < width && (p.gap || p.at.Sub(points[i-1].at) > 5*time.Second) {
			columns = append(columns, trafficPoint{})
		}
	}
	// Round the shared ceiling up in steps, so small variations around a
	// peak don't resize both plots on every refresh.
	var peak float64
	if len(rates) > 0 {
		slices.Sort(rates)
		// Ignore the highest tenth of non-idle samples once enough history exists.
		peak = rates[len(rates)-1-len(rates)/10]
		step := math.Pow10(int(math.Floor(math.Log10(peak)))) / 2
		if step > 0 {
			peak = math.Ceil(peak/step) * step
		}
	}
	return columns, peak
}

func trafficPlot(columns []trafficPoint, direction, width, height int, ceiling float64) [][]byte {
	rows := make([][]byte, height)
	for row := range rows {
		rows[row] = make([]byte, width)
	}
	// Two independent sample stacks fit in each Braille character. The center cell is shared by both graphs.
	dots := [4]byte{1, 2, 4, 64}
	if direction == 0 {
		dots = [4]byte{64, 4, 2, 1}
	}
	maxDots := 4 * (height - 1)
	for col, p := range columns {
		r := p.directions[direction]
		if !r.valid {
			continue
		}
		n := 0
		if ceiling > 0 {
			n = int(math.Round(min(1, r.bytes/ceiling) * float64(maxDots)))
		}
		for dot := 0; dot <= n; dot++ {
			distance := (dot + 3) / 4
			row := distance
			if direction == 0 {
				row = height - 1 - distance
			}
			// At zero, leave the two inner dots of the center cell empty.
			bit := dots[(dot+3)%4]
			if col%2 == 1 {
				if bit == 64 {
					bit = 128
				} else {
					bit <<= 3
				}
			}
			rows[row][col/2] |= bit
		}
	}
	return rows
}

// OneDark's network ramp, interpolated in sRGB. Only the chart uses RGB;
// termenv converts it to the terminal's supported palette.
func trafficTint(distance, height int) termenv.RGBColor {
	stops := [3][3]int{{0x98, 0xc3, 0x79}, {0xe5, 0xc0, 0x7b}, {0xe0, 0x6c, 0x75}}
	pos := 2 * float64(distance) / float64(height)
	section := min(1, int(pos))
	f := pos - float64(section)
	var rgb [3]int
	for channel, a := range stops[section] {
		b := stops[section+1][channel]
		rgb[channel] = a + int(math.Round(float64(b-a)*f))
	}
	return termenv.RGBColor(fmt.Sprintf("#%02x%02x%02x", rgb[0], rgb[1], rgb[2]))
}

func trafficGraphLine(ui display, masks []byte, distance, height int) string {
	var line strings.Builder
	for _, mask := range masks {
		if mask == 0 {
			line.WriteByte(' ')
		} else {
			line.WriteRune(0x2800 + rune(mask))
		}
	}
	if ui.Profile == termenv.Ascii {
		return line.String()
	}
	color := ui.Profile.Convert(trafficTint(distance, height))
	if ui.Profile == termenv.ANSI {
		palette := [3]termenv.Color{green, yellow, red}
		color = palette[int(math.Round(2*float64(distance)/float64(height)))]
	}
	return ui.color(line.String(), color)
}

func dashboard(ui display, status *statusSample, history []trafficPoint, width, height int) []string {
	body := watchBodyHeight(height)
	lines := []string{ui.String(watchText(i18n.T("traffic.trend"), width)).Bold().String(), ""}
	for _, line := range status.contextLines() {
		lines = append(lines, watchText(line, width))
	}
	lines = append(lines, "")
	// Keep equally tall halves around the shared seam. The watch frame
	// already reserves a blank row above its footer.
	halfHeight := max(3, (body-len(lines)-1)/2)
	upTitle, downTitle := i18n.T("traffic.up"), i18n.T("traffic.down")
	labelWidth := min(width, max(12, runewidth.StringWidth(upTitle), runewidth.StringWidth(downTitle)))
	const gutter = "  "
	plotWidth := max(0, width-labelWidth-len(gutter))
	// Each half contributes one dot row to the shared cell row at the seam.
	columns, ceiling := trafficColumns(history, 2*plotWidth)
	up := trafficPlot(columns, 0, plotWidth, halfHeight+1, ceiling)
	down := trafficPlot(columns, 1, plotWidth, halfHeight+1, ceiling)
	center := up[halfHeight]
	for col, mask := range down[0] {
		center[col] |= mask
	}
	drawHalf := func(graph [][]byte, direction int, title, raw string) {
		r := parseTrafficReading(raw)
		if r.total == "" {
			r.total = "—"
		}
		for i := 0; i < halfHeight; i++ {
			distance, row := halfHeight-i, i
			if direction == 1 {
				distance, row = i+1, i+1
			}
			label := ""
			switch distance {
			case 1:
				label = r.total
			case 2:
				label = r.rate
			case 3:
				label = title
			}
			label = runewidth.FillRight(watchText(label, labelWidth), labelWidth)
			if distance == 1 {
				label = ui.muted(label)
			}
			if plotWidth > 0 {
				label += gutter + trafficGraphLine(ui, graph[row], distance, halfHeight)
			}
			lines = append(lines, label)
		}
	}
	drawHalf(up, 0, upTitle, status.Traffic.Uplink)
	seam := ""
	if plotWidth > 0 {
		seam = strings.Repeat(" ", labelWidth) + gutter + trafficGraphLine(ui, center, 0, halfHeight)
	}
	lines = append(lines, seam)
	drawHalf(down, 1, downTitle, status.Traffic.Downlink)
	return lines
}
