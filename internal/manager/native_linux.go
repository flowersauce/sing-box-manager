package manager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"golang.org/x/sys/unix"
)

func tryLock(f *os.File) (bool, error) {
	err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

type nativeProcess struct {
	fd       int
	pid      int
	identity string
}

func openProcess(pid int) (*nativeProcess, error) {
	fd, err := unix.PidfdOpen(pid, 0)
	if errors.Is(err, unix.ESRCH) {
		return nil, os.ErrProcessDone
	}
	if err != nil {
		return nil, fmt.Errorf(i18n.T("process.pidfd"), pid, err)
	}
	p := &nativeProcess{fd: fd, pid: pid}
	err = p.identify()
	if err != nil {
		p.close()
		return nil, err
	}
	return p, nil
}

func (p *nativeProcess) identify() error {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", p.pid))
	if errors.Is(err, os.ErrNotExist) {
		return os.ErrProcessDone
	}
	if err != nil {
		return err
	}
	// The comm field in parentheses may itself contain spaces and ')'.
	end := bytes.LastIndexByte(stat, ')')
	fields := bytes.Fields(stat[end+1:])
	if end < 0 || len(fields) <= 19 {
		return fmt.Errorf(i18n.T("process.start.time"), p.pid)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return err
	}
	p.identity = strings.TrimSpace(string(boot)) + "/" + string(fields[19])
	exited, err := p.wait(0)
	if exited {
		return os.ErrProcessDone
	}
	return err
}

func (p *nativeProcess) close() { _ = unix.Close(p.fd) }
func (p *nativeProcess) stop(_ context.Context) error {
	err := unix.PidfdSendSignal(p.fd, unix.SIGTERM, nil, 0)
	if errors.Is(err, unix.ESRCH) {
		return os.ErrProcessDone
	}
	return err
}
func (p *nativeProcess) wait(timeout time.Duration) (bool, error) {
	deadline := time.Now().Add(timeout)
	for {
		fds := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
		ms := max(0, time.Until(deadline).Milliseconds())
		n, err := unix.Poll(fds, int(ms))
		if errors.Is(err, unix.EINTR) {
			continue
		}
		return n > 0, err
	}
}

func externalProcess(binary string) (int, error) {
	file, err := os.Stat(binary)
	if err != nil {
		return 0, err
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return 0, err
	}
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil {
			continue
		}
		dir := filepath.Join("/proc", entry.Name())
		info, err := os.Stat(filepath.Join(dir, "exe"))
		if err == nil && os.SameFile(file, info) {
			return pid, nil
		}
		// A matching but unreadable process may be a system-owned core.
		if errors.Is(err, os.ErrPermission) {
			comm, _ := os.ReadFile(filepath.Join(dir, "comm"))
			if strings.TrimSpace(string(comm)) == filepath.Base(binary) {
				return 0, fmt.Errorf(i18n.T("process.identity.denied"), pid)
			}
		}
	}
	return 0, nil
}

func SignalHelper(args []string) (bool, error) { return false, nil }

// ExternalCore detects a second running instance before provisioning a service.
func ExternalCore(binary string) (int, error) { return externalProcess(binary) }
