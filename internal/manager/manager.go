package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

type Status struct {
	Profile        string   `json:"profile,omitempty"`
	Autostart      string   `json:"autostart,omitempty"`
	APIStatus      string   `json:"api_status,omitempty"`
	Management     string   `json:"management,omitempty"`
	ConfigEntry    string   `json:"config_entry,omitempty"`
	Target         *Binding `json:"target,omitempty"`
	State          string   `json:"state"`
	PID            int      `json:"pid,omitempty"`
	SubState       string   `json:"sub_state,omitempty"`
	ExecStart      string   `json:"exec_start,omitempty"`
	ServiceWorkDir string   `json:"service_workdir,omitempty"`
	Log            string   `json:"log,omitempty"`
}

// Bind changes SBM settings only. Rebinding a running standalone process
// would discard the user's only verified stop target.
func (s Store) Bind(ctx context.Context, b Binding) error {
	if err := b.validate(); err != nil {
		return err
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	r, err := s.record()
	if err != nil {
		return err
	}
	if r != nil && !reflect.DeepEqual(r.Target, b) {
		p, err := r.open()
		if err != nil {
			return err
		}
		if p != nil {
			p.close()
			return fmt.Errorf(i18n.T("binding.stop.first"), r.PID)
		}
		if err := s.clearRecord(); err != nil {
			return err
		}
	}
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
	if b.Kind == "systemd" {
		return ServiceStatus(ctx, *b)
	}
	return s.processStatus(*b)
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
	if b.Kind == "systemd" {
		return changeService(ctx, *b, action, interactive)
	}
	return s.changeProcess(ctx, *b, action)
}

func (r *processRecord) open() (*nativeProcess, error) {
	p, err := openProcess(r.PID)
	if errors.Is(err, os.ErrProcessDone) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.identity != r.Identity {
		p.close()
		return nil, nil
	}
	return p, nil
}
