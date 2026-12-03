package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func mustFail(t *testing.T, bin string, args ...string) {
	t.Helper()
	if out, err := exec.Command(bin, args...).CombinedOutput(); err == nil {
		t.Fatalf("%v unexpectedly succeeded: %s", args, out)
	}
}

func TestStaleRecordAndUnrelatedProcess(t *testing.T) {
	bin, core, wd := isolatedCLI(t)
	seedExecutable(t, core, wd, nil, nil)
	invoke(t, bin, "sing-box", "start")
	t.Cleanup(func() { _ = exec.Command(bin, "sing-box", "stop").Run() })
	owned := observe(t, bin)
	// Even switching flags on the binding must not orphan a managed process.
	mustFail(t, bin, "init", "--bin", core, "--workdir", wd, "--config-dir", wd)
	if actual := observe(t, bin); actual != owned {
		t.Fatalf("rebind changed target: %v", actual)
	}

	other := exec.Command(core, "run")
	other.Dir = t.TempDir()
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	invoke(t, bin, "sing-box", "stop")
	foreign := observe(t, bin)
	if foreign.State != "external" || foreign.PID != other.Process.Pid {
		t.Fatalf("wrong process stopped: %v", foreign)
	}

	// Recreate a record with a PID which now belongs to another invocation.
	record := filepath.Join(os.Getenv("XDG_STATE_HOME"), "sbm", "process.json")
	if runtime.GOOS == "windows" {
		record = filepath.Join(os.Getenv("LOCALAPPDATA"), "SBM", "state", "process.json")
	}
	var status struct {
		Target json.RawMessage `json:"target"`
	}
	if err := json.Unmarshal(invoke(t, bin, "sing-box", "status", "--json"), &status); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(map[string]any{"target": status.Target, "pid": other.Process.Pid, "identity": "previous-process"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(record, data, 0600); err != nil {
		t.Fatal(err)
	}
	mustFail(t, bin, "sing-box", "stop")
	mustFail(t, bin, "sing-box", "start")
	if got := observe(t, bin); got != foreign {
		t.Fatalf("stale PID acted upon: %v", got)
	}
}

func TestConcurrentStarts(t *testing.T) {
	bin, core, wd := isolatedCLI(t)
	seedExecutable(t, core, wd, nil, []string{wd})
	t.Cleanup(func() { invoke(t, bin, "sing-box", "stop") })
	type result struct {
		out []byte
		err error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			out, err := exec.Command(bin, "sing-box", "start", "--json").Output()
			results <- result{out, err}
		}()
	}
	var pid int
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		var s observed
		if err := json.Unmarshal(result.out, &s); err != nil {
			t.Fatal(err)
		}
		if s.State != "running" || s.PID <= 0 || (pid != 0 && s.PID != pid) {
			t.Fatalf("concurrent starts: %d, %+v", pid, s)
		}
		pid = s.PID
	}
}

func TestStartupFailureCanBeRetried(t *testing.T) {
	bin, core, wd := isolatedCLI(t)
	seedExecutable(t, core, wd, nil, nil)
	t.Setenv("SBM_FIXTURE_FAIL", "yes")
	mustFail(t, bin, "sing-box", "start")
	if s := observe(t, bin); s.State != "stopped" {
		t.Fatal(s)
	}
	t.Setenv("SBM_FIXTURE_FAIL", "")
	invoke(t, bin, "sing-box", "start")
	invoke(t, bin, "sing-box", "stop")
}
