package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"strconv"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/manager"
)

const logsHelp = "logs.help"

type logOptions struct {
	lines  int
	follow bool
}

func (l *logOptions) flags(f *flag.FlagSet) {
	f.IntVar(&l.lines, "n", 50, i18n.T("logs.lines"))
	f.IntVar(&l.lines, "lines", 50, i18n.T("logs.lines"))
	f.BoolVar(&l.follow, "f", false, i18n.T("logs.follow"))
	f.BoolVar(&l.follow, "follow", false, i18n.T("logs.follow"))
}

func (l logOptions) run(ctx context.Context, store manager.Store, jsonOutput bool) error {
	if l.lines < 0 {
		return errors.New(i18n.T("logs.count.invalid"))
	}
	b, err := store.Binding()
	if err != nil {
		return err
	}
	if b == nil {
		return errors.New(i18n.T("logs.bind"))
	}
	if b.Kind != "systemd" {
		return errors.New(i18n.T("logs.service.only"))
	}
	args := []string{"--no-pager", "--lines=" + strconv.Itoa(l.lines)}
	if b.Scope == "user" {
		args = append(args, "--user-unit="+b.Unit)
	} else {
		args = append(args, "--system", "--unit="+b.Unit)
	}
	if jsonOutput {
		args = append(args, "--output=json")
	}
	if l.follow {
		args = append(args, "--follow")
	}
	cmd := exec.CommandContext(ctx, "journalctl", args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf(i18n.T("logs.read.failed"), b.Unit, err)
	}
	return nil
}
