//go:build !linux

package unitsetup

import (
	"context"
	"errors"
	"os"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

func (Environment) Apply(context.Context, Request, string) error {
	return errors.New(i18n.T("setup.systemd.only"))
}

func (Environment) RemovePackage(context.Context) error {
	return errors.New(i18n.T("setup.systemd.only"))
}

func clientBinary(binary string) string { return binary }

func (Environment) lockBase() (*os.File, error) { return nil, errors.New(i18n.T("setup.systemd.only")) }
func (Environment) serviceGID(context.Context, Plan, string) (int, error) {
	return 0, errors.New(i18n.T("setup.systemd.only"))
}

func checkSystemDir(string) error    { return errors.New(i18n.T("setup.systemd.only")) }
func exchangeDirs(a, b string) error { return errors.New(i18n.T("setup.systemd.only")) }
