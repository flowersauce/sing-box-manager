package manager

import (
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
	"unsafe"

	"github.com/flowersauce/sing-box-manager/internal/i18n"
	"golang.org/x/sys/windows"
)

func tryLock(f *os.File) (bool, error) {
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return err == nil, err
}
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
}

type nativeProcess struct {
	handle   windows.Handle
	pid      int
	identity string
}

func openProcess(pid int) (*nativeProcess, error) {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil, os.ErrProcessDone
	}
	if err != nil {
		return nil, err
	}
	p := &nativeProcess{handle: handle, pid: pid}
	var created, exited, kernel, user windows.Filetime
	if err = windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		p.close()
		return nil, err
	}
	p.identity = fmt.Sprintf("%08x%08x", created.HighDateTime, created.LowDateTime)
	done, err := p.wait(0)
	if done {
		err = os.ErrProcessDone
	}
	if err != nil {
		p.close()
		return nil, err
	}
	return p, nil
}
func (p *nativeProcess) close() { _ = windows.CloseHandle(p.handle) }
func (p *nativeProcess) wait(timeout time.Duration) (bool, error) {
	res, err := windows.WaitForSingleObject(p.handle, uint32(timeout.Milliseconds()))
	return res == windows.WAIT_OBJECT_0, err
}
func (p *nativeProcess) stop(ctx context.Context) error {
	// Attach from a short-lived helper, preserving the caller's own console.
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, exe, "__signal", strconv.Itoa(p.pid), p.identity)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	out, err := cmd.CombinedOutput()
	if err != nil {
		if done, _ := p.wait(0); done {
			return os.ErrProcessDone
		}
		return fmt.Errorf(i18n.T("process.signal.failed"), p.pid, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// SignalHelper handles the private one-shot command used by stop. Keep the
// process handle open across validation and console attachment to pin the PID.
func SignalHelper(args []string) (bool, error) {
	if len(args) == 0 || args[0] != "__signal" {
		return false, nil
	}
	if len(args) != 3 {
		return true, errors.New(i18n.T("process.console.invalid"))
	}
	pid, err := strconv.Atoi(args[1])
	if err != nil || pid <= 0 {
		return true, errors.New(i18n.T("process.pid.invalid"))
	}
	store, err := UserStore()
	if err != nil {
		return true, err
	}
	b, err := store.binding()
	if err != nil {
		return true, err
	}
	if b == nil || b.Kind != "executable" {
		return true, errors.New(i18n.T("process.core.unbound"))
	}
	p, err := store.owned(*b)
	if err != nil {
		return true, err
	}
	if p == nil {
		return true, os.ErrProcessDone
	}
	defer p.close()
	if p.pid != pid || p.identity != args[2] {
		return true, errors.New(i18n.T("process.identity.changed"))
	}
	dll := windows.NewLazySystemDLL("kernel32.dll")
	dll.NewProc("FreeConsole").Call()
	if ok, _, err := dll.NewProc("AttachConsole").Call(uintptr(pid)); ok == 0 {
		return true, err
	}
	defer dll.NewProc("FreeConsole").Call()
	// Do not signal other clients if this isn't the dedicated console.
	var clients [2]uint32
	n, _, err := dll.NewProc("GetConsoleProcessList").Call(uintptr(unsafe.Pointer(&clients[0])), uintptr(len(clients)))
	if n == 0 {
		return true, err
	}
	if n != 2 || (clients[0] != uint32(pid) && clients[1] != uint32(pid)) {
		return true, errors.New(i18n.T("process.console.unknown"))
	}
	if done, e := p.wait(0); e != nil || done {
		if done {
			return true, os.ErrProcessDone
		}
		return true, e
	}
	// Ctrl+Break reaches Go's os.Interrupt handler even when the launching
	// shell ignores Ctrl+C. Only the helper ignores this particular event.
	ignoreBreak := windows.NewCallback(func(event uint32) uintptr {
		if event == windows.CTRL_BREAK_EVENT {
			return 1
		}
		return 0
	})
	if ok, _, err := dll.NewProc("SetConsoleCtrlHandler").Call(ignoreBreak, 1); ok == 0 {
		return true, err
	}
	return true, windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, 0)
}

func externalProcess(binary string) (int, error) {
	target, err := os.Stat(binary)
	if err != nil {
		return 0, err
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(snap)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), filepath.Base(binary)) {
			continue
		}
		p, e := openProcess(int(entry.ProcessID))
		if errors.Is(e, os.ErrProcessDone) {
			continue
		}
		if e != nil {
			return 0, fmt.Errorf(i18n.T("process.pid.unknown"), entry.ProcessID, e)
		}
		buf := make([]uint16, 32768)
		size := uint32(len(buf))
		e = windows.QueryFullProcessImageName(p.handle, 0, &buf[0], &size)
		p.close()
		if e != nil {
			return 0, e
		}
		file, e := os.Stat(windows.UTF16ToString(buf[:size]))
		if e == nil && os.SameFile(file, target) {
			return int(entry.ProcessID), nil
		}
	}
	if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
		return 0, nil
	}
	return 0, err
}
