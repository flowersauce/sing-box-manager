//go:build linux

package manager

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

type Binding struct {
	Kind  string `json:"kind"`
	Unit  string `json:"unit"`
	Scope string `json:"scope"`
}

func (b Binding) Label() string { return b.Unit + i18n.T("binding.system.service") }

// A literal service name, never a systemctl option, pattern or template.
var unitName = regexp.MustCompile(`^[a-zA-Z0-9_.:@\\-]+\.service$`)

func Service(unit string) (Binding, error) {
	b := Binding{Kind: "systemd", Unit: unit, Scope: "system"}
	return b, b.validate()
}

func (b Binding) validate() error {
	if b.Kind != "systemd" || b.Scope != "system" {
		return errors.New(i18n.T("binding.system.required"))
	}
	if !unitName.MatchString(b.Unit) || strings.HasPrefix(b.Unit, "-") || strings.HasSuffix(b.Unit, "@.service") {
		return fmt.Errorf(i18n.T("binding.unit.name"), b.Unit)
	}
	return nil
}
