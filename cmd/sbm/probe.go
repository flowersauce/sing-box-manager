//go:build linux

package main

import (
	"context"
	"fmt"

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
