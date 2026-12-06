package main

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
	"github.com/muesli/cancelreader"
	"golang.org/x/term"
)

// OSC 52 targets the terminal clipboard, including across SSH.
func copyConnections(out io.Writer, rows []unitsetup.Connection) error {
	var tsv strings.Builder
	tsv.WriteString(strings.Join(connectionHeader(), "\t"))
	for _, row := range rows {
		fields := connectionFields(row)
		for i, field := range fields {
			fields[i] = watchText(field, 0)
		}
		tsv.WriteByte('\n')
		tsv.WriteString(strings.Join(fields, "\t"))
	}
	_, err := fmt.Fprintf(out, "\x1b]52;c;%s\x07", base64.StdEncoding.EncodeToString([]byte(tsv.String())))
	return err
}

type watchView struct {
	sample    *monitorSample
	paused    bool
	offset    int
	page      int
	history   []trafficPoint
	copyUntil time.Time
	gap       bool
}

func (v *watchView) frame(ui display, width, height int) []string {
	var lines []string
	var total, visible int
	if v.sample != nil {
		if v.sample.status != nil {
			lines = dashboard(ui, v.sample.status, v.history, width, height)
			total, visible = len(lines), watchBodyHeight(height)
			v.offset = min(v.offset, max(0, total-visible))
			lines = lines[v.offset:min(total, v.offset+visible)]

		} else {
			body := watchBodyHeight(height)
			total, visible = len(v.sample.rows), connectionPageSize(body)
			v.offset = min(v.offset, max(0, total-visible))
			lines = liveConnections(ui, v.sample.rows[v.offset:], width, body)
		}
	}
	v.page = max(1, visible)
	hint := i18n.T("watch.pause")
	if v.paused {
		hint = i18n.T("watch.resume")
	}
	if v.sample != nil && v.sample.status == nil {
		label := "watch.copy"
		if time.Now().Before(v.copyUntil) {
			label = "watch.copy.sent"
		}
		hint += " · " + i18n.T(label)
	}
	if total > visible {
		hint += fmt.Sprintf(" · %d–%d/%d · %s", v.offset+1, v.offset+visible, total, i18n.T("watch.scroll"))
	}
	return watchFrame(ui, lines, width, height, hint+" · "+i18n.T("watch.exit"))
}

func interactiveMonitor(parent context.Context, sample func(context.Context) (monitorSample, error)) error {
	input := os.Stdin
	if !term.IsTerminal(int(input.Fd())) {
		var err error
		input, err = os.Open("/dev/tty")
		if err != nil {
			return errors.New(i18n.T("watch.tty"))
		}
		defer input.Close()
	}
	reader, err := cancelreader.NewReader(input)
	if err != nil {
		return err
	}
	defer reader.Close()
	ui := terminalDisplay(os.Stdout)
	fd := int(input.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return err
	}
	defer term.Restore(fd, state)
	fmt.Print("\x1b[?1049h\x1b[?25l\x1b[?1000h\x1b[?1006h")
	defer fmt.Print("\x1b[?1006l\x1b[?1000l\x1b[?25h\x1b[?1049l")

	ctx, cancel := context.WithCancel(parent)
	keys := make(chan watchKey)
	inputDone := make(chan struct{})
	go func() {
		defer close(inputDone)
		readWatchKeys(ctx, reader, keys)
	}()
	resize := make(chan os.Signal, 1)
	signal.Notify(resize, syscall.SIGWINCH)
	defer signal.Stop(resize)
	type result struct {
		sample monitorSample
		err    error
	}
	results := make(chan result, 1)
	pending := false
	defer func() {
		cancel()
		reader.Cancel()
		<-inputDone
		if pending {
			<-results
		}
	}()

	var view watchView
	var screen watchScreen
	var next <-chan time.Time
	start := func() {
		pending = true
		next = nil
		go func() {
			snap, err := sample(ctx)
			results <- result{snap, err}
		}()
	}
	start()
	for {
		width, height, _ := term.GetSize(int(os.Stdout.Fd()))
		if width <= 0 {
			width = 80
		}
		if height <= 0 {
			height = 24
		}
		if err := screen.draw(os.Stdout, view.frame(ui, width, height), width); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case key, ok := <-keys:
			if !ok {
				return io.EOF
			}
			switch key {
			case keyCopy:
				if view.sample != nil && view.sample.status == nil {
					if err := copyConnections(os.Stdout, view.sample.rows); err != nil {
						return err
					}
					view.copyUntil = time.Now().Add(2 * time.Second)
				}
			case keyQuit:
				return nil
			case keyPause:
				view.paused = !view.paused
				view.gap = true
				next = nil
				if !view.paused && !pending {
					start()
				}
			case keyUp:
				view.offset = max(0, view.offset-1)
			case keyDown:
				view.offset++
			case keyPageUp:
				view.offset = max(0, view.offset-view.page)
			case keyPageDown:
				view.offset += view.page
			}
		case <-resize:
		case <-next:
			start()
		case r := <-results:
			pending = false
			// Keep the displayed snapshot, including its sort order, while paused.
			if view.paused && view.sample != nil {
				continue
			}
			if r.err != nil {
				return r.err
			}
			view.sample = &r.sample
			if r.sample.status != nil {
				view.history = recordTraffic(view.history, time.Now(), r.sample.status.Traffic, view.gap)
				limit := max(2, 2*width)
				if len(view.history) > limit {
					view.history = view.history[len(view.history)-limit:]
				}
				view.gap = false
			}
			if !view.paused {
				next = time.After(monitorInterval)
			}
		}
	}
}
