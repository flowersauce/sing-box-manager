//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"github.com/flowersauce/sing-box-manager/internal/unitsetup"
)

func probeAddress(ctx context.Context, env unitsetup.Environment, p unitsetup.Plan, profile, label, flag string, opt options) (string, error) {
	candidates, err := env.ProbeCandidates(ctx, p, profile)
	if err != nil {
		return "", fmt.Errorf(i18n.T("proxy.read.failed"), label, flag, err)
	}
	if len(candidates) == 1 {
		return candidates[0], nil
	}
	if !opt.interactive() {
		if len(candidates) == 0 {
			return "", fmt.Errorf(i18n.T("proxy.not.found"), label, flag)
		}
		return "", fmt.Errorf(i18n.T("proxy.ambiguous"), label, flag)
	}
	if len(candidates) > 1 {
		value, err := opt.prompt.selectPrompt(label, candidates).RunPrompt()
		if err == nil {
			fmt.Fprintln(opt.prompt, opt.prompt.completed(label, value))
		}
		return value, err
	}
	return opt.prompt.proxyPrompt(label + i18n.T("proxy.no.candidates")).RunPrompt()
}

func configureSwitchProbes(ctx context.Context, env unitsetup.Environment, p unitsetup.Plan, c *unitsetup.ProfileChange, opt options) error {
	// Preserve the documented single override for callers supplying one URL
	// for both profiles. With no target override each profile is read separately.
	if c.Proxy != "" {
		return nil
	}
	var err error
	target, profile := p, c.Name
	if c.Action == "update" {
		dir, err := os.MkdirTemp("", "sbm-probe-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		if err := os.WriteFile(filepath.Join(dir, "config.json"), c.Config, 0600); err != nil {
			return err
		}
		target.Active, profile = dir, ""
	}
	c.Proxy, err = probeAddress(ctx, env, target, profile, i18n.T("proxy.target"), "--proxy", opt)
	if err != nil {
		return err
	}
	if c.PreviousProxy == "" {
		c.PreviousProxy, err = probeAddress(ctx, env, p, "", i18n.T("proxy.current"), "--previous-proxy", opt)
	}
	return err
}
