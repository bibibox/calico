//go:build unix

package nodetest

import (
	"os"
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
