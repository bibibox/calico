//go:build unix

package nodetest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestRunTimeoutKillsProcessGroupNoOrphans(t *testing.T) {
	t.Parallel()
	LookPath(t)

	pidFile := filepath.Join(t.TempDir(), "child.pid")
	// Spawn a detached-stdio child process in the same process group and block forever.
	script := `
const fs = require("fs");
const cp = require("child_process");
const child = cp.spawn(process.execPath, ["-e", "setTimeout(() => {}, 60000)"], { stdio: "ignore" });
fs.writeFileSync(process.argv[1], String(child.pid));
setTimeout(() => {}, 60000);
`
	start := time.Now()
	_, err := Run(t, Options{Timeout: 600 * time.Millisecond}, "-e", script, pidFile)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error, got nil")
	}
	if !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error message, got: %v", err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("timeout took too long (%v), process group may have leaked", elapsed)
	}

	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		// Node timed out before even writing child pid — still bounded and clean.
		return
	}
	childPID, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if parseErr != nil || childPID <= 0 {
		t.Fatalf("invalid child pid %q: %v", string(raw), parseErr)
	}

	// Poll briefly for kernel teardown after SIGKILL to -pgid.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(childPID, 0); err != nil {
			return // Child is gone (ESRCH) -> zero orphans!
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("grandchild node process %d survived process-group kill after timeout", childPID)
}

func TestRunNormalExitKillsGrandchildProcessGroup(t *testing.T) {
	t.Parallel()
	LookPath(t)

	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	script := `
const fs = require("fs");
const cp = require("child_process");
const child = cp.spawn(process.execPath, ["-e", "setTimeout(() => {}, 60000)"], { stdio: "ignore" });
fs.writeFileSync(process.argv[1], String(child.pid));
child.unref();
`
	out, err := Run(t, Options{Timeout: 10 * time.Second}, "-e", script, pidFile)
	if err != nil {
		t.Fatalf("Run failed unexpectedly: %v\n%s", err, string(out))
	}

	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("read grandchild pid file: %v", readErr)
	}
	childPID, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if parseErr != nil || childPID <= 0 {
		t.Fatalf("invalid grandchild pid %q: %v", string(raw), parseErr)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(childPID, 0); err != nil {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("grandchild node process %d survived deferred process-group kill on normal exit", childPID)
}

func TestKillProcGroupByPIDGuards(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		pid  int
	}{
		{"negative", -42},
		{"zero", 0},
		{"init", 1},
		{"self_pid", os.Getpid()},
		{"self_pgid", syscall.Getpgrp()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := killProcGroupByPID(tc.pid); err != nil {
				t.Fatalf("killProcGroupByPID(%d) returned error %v, want nil", tc.pid, err)
			}
		})
	}
}

func TestWaitAndKillFallbackKeepsCancelLive(t *testing.T) {
	t.Parallel()
	nodeBin := LookPath(t)

	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()

	cmd := exec.CommandContext(ctx, nodeBin, "-e", "setTimeout(() => {}, 60000)")
	pg := configureProcGroup(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start failed: %v", err)
	}

	start := time.Now()
	err := pg.waitAndKillWith(cmd, func(int) bool { return false })
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout kill error when waitNoReap returns false, got nil")
	}
	if ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("expected context DeadlineExceeded, got %v (wait err=%v)", ctx.Err(), err)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("fallback path blocked too long (%v); killIfLive was likely suppressed", elapsed)
	}
	pg.mu.Lock()
	reaped := pg.reaped
	pg.mu.Unlock()
	if !reaped {
		t.Fatalf("expected pg.reaped to be true after cmd.Wait returns")
	}
}
