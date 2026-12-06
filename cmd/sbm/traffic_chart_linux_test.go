package main

import (
	"io"
	"math/bits"
	"strings"
	"testing"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/mattn/go-runewidth"
	"github.com/muesli/termenv"
)

func TestChartHistory(t *testing.T) {
	start := time.Unix(1000, 0)
	var history []trafficPoint
	add := func(second int, rate string, gap bool) {
		history = recordTraffic(history, start.Add(time.Duration(second)*time.Second), unitsetup.Traffic{
			Uplink: rate + " (99 MB total)", Downlink: "0 B/s (20 GB total)",
		}, gap)
	}

	add(60, "1.5 kB/s", false)
	add(64, "0 B/s", true)
	if len(history) != 2 || history[0].directions[0].bytes != 1500 || history[0].directions[0].total != "94.4 MiB" {
		t.Fatal(history)
	}
	cols, ceiling := trafficColumns(history, 61)
	graph := trafficPlot(cols, 0, 61, 3, ceiling)
	// Newest first, one blank after pause, then the peak at the third column.
	for i, row := range graph {
		for col, mask := range row {
			want := col == 1 || (col == 0 && i == 2)
			if (mask != 0) != want {
				t.Fatalf("unexpected mask %08b at %d,%d", mask, i, col)
			}
		}
	}
	history[1].gap = false
	cols, ceiling = trafficColumns(history, 61)
	if len(cols) != 2 {
		t.Fatal("invented columns between observations", len(cols))
	}
	graph = trafficPlot(cols, 1, 61, 3, ceiling)
	for i, row := range graph {
		for col, mask := range row {
			if (mask != 0) != (i == 0 && col == 0) {
				t.Fatalf("unexpected zero-rate mask %08b at %d,%d", mask, i, col)
			}
		}
	}
	if parseTrafficReading("unknown").valid {
		t.Fatal("unknown rate recorded as zero")
	}
}

func TestDashboardAndConnectionViews(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	traffic := unitsetup.Traffic{Uplink: "166 B/s (4.2 MB total)", Downlink: "144 B/s (133.8 MB total)"}
	s := statusSample{Profile: "local", Traffic: traffic}
	history := recordTraffic(nil, time.Now(), traffic, false)
	for _, width := range []int{32, 80, 120} {
		lines := dashboard(ui, &s, history, width, 24)
		text := strings.Join(lines, "\n")
		for _, wanted := range []string{"166 B/s", "144 B/s", "4 MiB", "127.6 MiB", "local"} {
			if !strings.Contains(text, wanted) {
				t.Fatalf("missing %s at width %d", wanted, width)
			}
		}
		first := 0
		for first < len(lines) && !strings.HasPrefix(lines[first], "上传") {
			first++
		}
		for i, want := range []string{"上传", "166 B/s", "4 MiB", "", "127.6 MiB", "144 B/s", "下载"} {
			if first+i >= len(lines) {
				t.Fatalf("missing readout %q: %s", want, text)
			}
			line := lines[first+i]
			left, _, _ := strings.Cut(line, "  ")
			if strings.TrimSpace(left) != want || (want == "" && !strings.ContainsRune(line, 0x2800+0x41)) {
				t.Fatalf("readout %d at %d columns: %q, want %q", i, width, line, want)
			}
		}
		if strings.ContainsAny(text, "╭╮│─┼╯╰") {
			t.Fatalf("unexpected chart border: %s", text)
		}
		for _, l := range lines {
			if runewidth.StringWidth(l) > width {
				t.Fatalf("oversized row %q", l)
			}
		}
		v := watchView{sample: &monitorSample{rows: []unitsetup.Connection{{Destination: "site"}}}}
		frame := strings.Join(v.frame(ui, width, 8), "\n")
		if !strings.HasPrefix(frame, connectionHeader()[0]) || !strings.Contains(frame, "site") {
			t.Fatal("missing connection table", frame)
		}
	}
}

func TestMirroredTrafficPixels(t *testing.T) {
	var history []trafficPoint
	for i, rate := range []string{"10 B/s", "0 B/s", "85 B/s", "100 B/s", "33 B/s"} {
		history = recordTraffic(history, time.Unix(int64(i), 0), unitsetup.Traffic{Uplink: rate, Downlink: rate}, false)
	}
	cols, ceiling := trafficColumns(history, 61)
	up := trafficPlot(cols, 0, 61, 4, ceiling)
	down := trafficPlot(cols, 1, 61, 4, ceiling)
	// Braille dots 1/7, 2/3, 4/8 and 5/6 swap across a horizontal mirror.
	for row, line := range up {
		mirrored := down[len(up)-1-row]
		for col, mask := range line {
			var want byte
			for bit, reflected := range []uint{6, 2, 1, 7, 5, 4, 0, 3} {
				if mask&(1<<bit) != 0 {
					want |= 1 << reflected
				}
			}
			if mirrored[col] != want {
				t.Fatalf("cell (%d,%d): %08b mirrored as %08b, want %08b", col, row, mask, mirrored[col], want)
			}
		}
	}
}

func TestTrafficSharedScale(t *testing.T) {
	// 16 dots high: half the rate must fill eight rather than sixteen.
	history := recordTraffic(nil, time.Now(), unitsetup.Traffic{Uplink: "100 B/s", Downlink: "50 B/s"}, false)
	cols, ceiling := trafficColumns(history, 20)
	for direction, want := range []int{16, 8} {
		dots := 0
		for _, row := range trafficPlot(cols, direction, 20, 5, ceiling) {
			dots += bits.OnesCount8(row[0])
		}
		if dots-1 != want {
			t.Fatalf("direction %d: %d dots above baseline, want %d", direction, dots-1, want)
		}
	}
}

func TestTrafficGradient(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.TrueColor))}
	for i, want := range []string{"152;195;121", "229;192;123", "224;108;117"} {
		if out := trafficGraphLine(ui, []byte{1}, i, 2); !strings.Contains(out, "38;2;"+want+"m") {
			t.Fatalf("level %d: %q", i, out)
		}
	}
}

func TestIECOutput(t *testing.T) {
	if _, ok := bytesPerSecond("10 Mb/s"); ok {
		t.Fatal("bit rate interpreted as bytes")
	}
	for input, want := range map[string]string{
		"0 B/s (0 B total)":   "0 B/s (0 B total)",
		"↑1.0 MB/s ↓100 MB/s": "↑976.6 KiB/s ↓95.4 MiB/s",
		"↑1 KiB ↓1.5 MiB":     "↑1 KiB ↓1.5 MiB",
		"↑1.0 kB ↓1024 B":     "↑1000 B ↓1 KiB",
		"1 GB/s (1 TB total)": "953.7 MiB/s (931.3 GiB total)",
		"—":                   "—",
	} {
		if got := iecTrafficText(input); got != want {
			t.Errorf("%s: %s, want %s", input, got, want)
		}
	}
}

func TestChartClipsIsolatedPeak(t *testing.T) {
	var history []trafficPoint
	for i := range 10 {
		rate := "50 B/s"
		if i == 9 {
			rate = "1 MiB/s"
		}
		history = recordTraffic(history, time.Unix(int64(i), 0), unitsetup.Traffic{Uplink: rate}, false)
	}
	columns, ceiling := trafficColumns(history, 10)
	graph := trafficPlot(columns, 0, 5, 3, ceiling)
	if ceiling != 50 || graph[0][4] != 0xff || columns[0].directions[0].bytes != 1048576 {
		t.Fatal(ceiling, graph)
	}
}

func TestDashboardHeight(t *testing.T) {
	ui := display{Output: termenv.NewOutput(io.Discard, termenv.WithProfile(termenv.Ascii))}
	status := statusSample{Profile: "work"}
	status.Nodes.Paths = [][]string{{"group", "tokyo"}}
	view := watchView{sample: &monitorSample{status: &status}}
	for _, height := range []int{8, 24, 80} {
		frame := view.frame(ui, 44, height)
		if frame[1] != "" || !strings.Contains(frame[2], "work") || !strings.Contains(frame[3], "tokyo") || frame[4] != "" || frame[height-2] != "" {
			t.Fatal(frame)
		}
		lines := dashboard(ui, &status, nil, 44, height)
		if height >= 24 && len(lines) < watchBodyHeight(height)-1 {
			t.Fatalf("unused chart space at height %d", height)
		}
	}
}
