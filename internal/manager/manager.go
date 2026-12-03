//go:build linux

package manager

import (
	"context"
	"errors"
	"path/filepath"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

type NodeSelection struct {
	Available bool       `json:"available"`
	Paths     [][]string `json:"paths,omitempty"`
}

type Status struct {
	CurrentNodes   *NodeSelection `json:"current_nodes,omitempty"`
	Profile        string         `json:"profile,omitempty"`
	Autostart      string         `json:"autostart,omitempty"`
	APIStatus      string         `json:"api_status,omitempty"`
	Management     string         `json:"management,omitempty"`
	ConfigEntry    string         `json:"config_entry,omitempty"`
	Target         *Binding       `json:"target,omitempty"`
	State          string         `json:"state"`
	PID            int            `json:"pid,omitempty"`
	SubState       string         `json:"sub_state,omitempty"`
	ExecStart      string         `json:"exec_start,omitempty"`
	ServiceWorkDir string         `json:"service_workdir,omitempty"`
}

func (s Store) Bind(ctx context.Context, b Binding) error {
	if err := b.validate(); err != nil {
		return err
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	return writeJSON(filepath.Join(s.configDir, "binding.json"), b)
}

func (s Store) Status(ctx context.Context) (Status, error) {
	b, err := s.binding()
	if err != nil {
		return Status{State: "unknown"}, err
	}
	if b == nil {
		return Status{State: "unbound"}, nil
	}
	return ServiceStatus(ctx, *b)
}

func (s Store) Change(ctx context.Context, action string, interactive bool) (Status, error) {
	if action != "start" && action != "stop" {
		return Status{}, errors.New(i18n.T("service.unknown.action"))
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return Status{}, err
	}
	defer lock.Close()
	b, err := s.binding()
	if err != nil {
		return Status{}, err
	}
	if b == nil {
		return Status{}, errors.New(i18n.T("binding.required"))
	}
	return changeService(ctx, *b, action, interactive)
}
