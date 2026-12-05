package main

import (
	"strings"
	"testing"
)

func TestRateOrder(t *testing.T) {
	if rateValue("↑1.6 kB/s ↓1 MB/s") != 1001600 || rateValue("-") != 0 {
		t.Fatal("incorrect combined rate")
	}
}
func TestMonitorCompletion(t *testing.T) {
	bin := isolatedCLI(t)
	for _, path := range [][]string{{"sing-box", "connection", "list"}, {"sing-box", "status"}, {}} {
		out := string(invoke(t, bin, append([]string{"__complete"}, path...)...))
		if !strings.Contains(out, "--watch\n") {
			t.Fatal(path, out)
		}
	}
}
