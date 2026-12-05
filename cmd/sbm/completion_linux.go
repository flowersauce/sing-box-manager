package main

import (
	"flag"
	"fmt"
	"slices"
	"strings"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

// Shell adapters pass complete words before the cursor. Only command metadata
// is consulted, so Tab works before init and while the service is stopped.
func complete(words []string) {
	var path []string
	f := flag.NewFlagSet("completion", flag.ContinueOnError)
	var common options
	common.flags(f)
	skip := false
	for _, w := range words {
		if skip {
			skip = false
			continue
		}
		if strings.HasPrefix(w, "-") {
			switch w {
			case "--name", "--source", "--proxy", "--previous-proxy", "--url", "--service", "--bin", "--config-dir", "--group", "--node", "--wait", "--lines", "-n":
				skip = true
			}
			continue
		}
		if len(path) == 0 && w == "help" {
			continue
		}
		path = append(path, w)
	}
	if skip {
		return
	}
	command := strings.Join(path, " ")
	candidates := []string{"--help", "-h"}
	switch command {
	case "":
		candidates = append(candidates, "help", "init", "settings", "profile", "sing-box", "--watch", "--version")
	case "profile":
		for name := range profileCommands {
			candidates = append(candidates, name)
		}
	case "init":
		var o initOptions
		o.flags(f)
	case "settings":
		candidates = append(candidates, "language")
	case "settings language":
		candidates = append(candidates, i18n.Modes()...)
	case "sing-box":
		candidates = append(candidates, "status", "start", "stop", "autostart", "logs", "node", "connection")
	case "sing-box node":
		candidates = append(candidates, "list", "test", "select")
	case "sing-box connection":
		candidates = append(candidates, "list")
	case "sing-box connection list", "sing-box status":
		candidates = append(candidates, "--watch")
	case "sing-box autostart":
		candidates = append(candidates, "on", "off")
	case "sing-box logs":
		var o logOptions
		o.flags(f)
	case "sing-box node select":
		candidates = append(candidates, "--group", "--node")
	case "sing-box node test":
		candidates = append(candidates, "--group", "--wait")
	default:
		if len(path) >= 2 && path[0] == "profile" {
			var o configOptions
			o.flags(f, path[1])
		}
	}
	f.VisitAll(func(v *flag.Flag) {
		if v.Name == "approved-plan" {
			return
		}
		prefix := "--"
		if len(v.Name) == 1 {
			prefix = "-"
		}
		candidates = append(candidates, prefix+v.Name)
	})
	slices.Sort(candidates)
	for _, c := range slices.Compact(candidates) {
		fmt.Println(c)
	}
}
