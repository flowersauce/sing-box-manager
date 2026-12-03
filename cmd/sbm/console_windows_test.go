package main

import (
	"os"
	"os/exec"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestCoreSurvivesConsoleClose(t *testing.T) {
	if os.Getenv("SBM_TEST_CONSOLE_HOST") == "1" {
		// This process owns the temporary console. Run SBM in that console
		// and check that only the terminal host remains after start returns.
		t.Setenv("SBM_CLI_TEST", "1")
		bin, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		invoke(t, bin, "sing-box", "start", "--no-input")
		var clients [8]uint32
		list := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleProcessList")
		n, _, err := list.Call(uintptr(unsafe.Pointer(&clients[0])), uintptr(len(clients)))
		if n != 1 || clients[0] != uint32(os.Getpid()) {
			t.Fatalf("unexpected console clients %v (count %d, %v)", clients, n, err)
		}
		return
	}
	bin, core, work := isolatedCLI(t)
	seedExecutable(t, core, work, nil, nil)
	t.Cleanup(func() { invoke(t, bin, "sing-box", "stop") })
	host := exec.Command(bin, "-test.run=^TestCoreSurvivesConsoleClose$")
	host.Env = append(os.Environ(), "SBM_CLI_TEST=0", "SBM_TEST_CONSOLE_HOST=1")
	host.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_CONSOLE, HideWindow: true}
	if out, err := host.CombinedOutput(); err != nil {
		t.Fatalf("temporary console: %v: %s", err, out)
	}
	if s := observe(t, bin); s.State != "running" || s.PID <= 0 {
		t.Fatalf("after closing the console: %v", s)
	}
}
