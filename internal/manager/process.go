package manager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"reflect"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
)

func (s Store) owned(b Binding) (*nativeProcess, error) {
	r, err := s.record()
	if err != nil || r == nil {
		return nil, err
	}
	p, err := r.open()
	if p != nil && !reflect.DeepEqual(b, r.Target) {
		p.close()
		return nil, fmt.Errorf(i18n.T("process.other.binding"), r.PID)
	}
	return p, err
}

func (s Store) processStatus(b Binding) (Status, error) {
	result, p, err := s.inspectProcess(b)
	if p != nil {
		p.close()
	}
	return result, err
}

func (s Store) inspectProcess(b Binding) (Status, *nativeProcess, error) {
	result := Status{Target: &b, State: "unknown"}
	p, err := s.owned(b)
	if err != nil {
		return result, nil, err
	}
	if p != nil {
		result.State, result.PID, result.Log = "running", p.pid, s.logPath()
		return result, p, nil
	}
	pid, err := externalProcess(b.Binary)
	if err != nil {
		return result, nil, err
	}
	if pid != 0 {
		result.State, result.PID = "external", pid
	} else {
		result.State = "stopped"
	}
	return result, nil, nil
}

func (s Store) changeProcess(ctx context.Context, b Binding, action string) (Status, error) {
	status, p, err := s.inspectProcess(b)
	if err != nil {
		return status, err
	}
	switch status.State {
	case "external":
		return status, fmt.Errorf(i18n.T("process.external"), status.PID)
	case "running":
		defer p.close()
		if action == "start" {
			return status, nil
		}
		if err := p.stop(ctx); err != nil && !errors.Is(err, os.ErrProcessDone) {
			return status, err
		}
		exited, err := p.wait(10 * time.Second)
		if err != nil {
			return status, err
		}
		if !exited {
			return status, fmt.Errorf(i18n.T("process.exit.pending"), p.pid, s.logPath())
		}
	case "stopped":
		if action == "start" {
			return s.launch(b)
		}
	}
	if err := s.clearRecord(); err != nil {
		return status, err
	}
	status.State, status.PID = "stopped", 0
	return status, nil
}

func (s Store) launch(b Binding) (Status, error) {
	result := Status{Target: &b, State: "unknown", Log: s.logPath()}
	if err := os.MkdirAll(s.stateDir, 0700); err != nil {
		return result, err
	}
	logfile, err := os.OpenFile(s.logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return result, err
	}
	defer logfile.Close()

	// The core owns its session/console and has no pipe to the calling terminal.
	cmd := exec.Command(b.Binary, b.runArgs()...)
	cmd.Dir, cmd.Stdout, cmd.Stderr = b.WorkDir, logfile, logfile
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return result, fmt.Errorf(i18n.T("process.start.failed"), b.Binary, err)
	}
	p, err := openProcess(cmd.Process.Pid)
	if err == nil {
		defer p.close()
		err = writeJSON(s.recordPath(), processRecord{Target: b, PID: p.pid, Identity: p.identity})
	}
	if err != nil {
		// Only this just-created child can be affected by the rollback.
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		return result, fmt.Errorf(i18n.T("process.record.failed"), s.logPath(), err)
	}
	defer cmd.Process.Release()
	// Catch immediate config/port errors. Running is process liveness, not
	// a guarantee that the user's proxy endpoint is healthy.
	exited, err := p.wait(350 * time.Millisecond)
	if err != nil {
		return result, err
	}
	if exited {
		_, _ = cmd.Process.Wait()
		if err := s.clearRecord(); err != nil {
			return result, err
		}
		result.State = "stopped"
		return result, fmt.Errorf(i18n.T("process.early.exit"), s.logPath())
	}
	result.State, result.PID = "running", p.pid
	return result, nil
}
