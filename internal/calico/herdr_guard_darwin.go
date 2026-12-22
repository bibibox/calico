//go:build darwin

package calico

import (
	"context"
	"os/exec"
	"syscall"
	"time"
)

func enableChildSubreaper() error {
	// macOS does not provide Linux's PR_SET_CHILD_SUBREAPER; teardown snapshots
	// the full descendant tree via `ps` before signaling the direct child and
	// sweeps both captured PIDs/PGIDs and any remaining descendants.
	return nil
}

func configureHerdrGuardSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func configureHerdrChildSysProcAttr(cmd *exec.Cmd, _ bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func listDescendantProcs(rootPID int) []procTreeEntry {
	if rootPID <= 1 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,pgid=,stat=").Output()
	if err != nil {
		return nil
	}
	return descendantsFromTable(rootPID, parsePSProcTable(string(out)))
}
