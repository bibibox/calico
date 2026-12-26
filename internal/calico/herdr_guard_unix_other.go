//go:build unix && !linux

package calico

import (
	"context"
	"os/exec"
	"slices"
	"syscall"
	"time"
)

func enableChildSubreaper() error {
	// Neither macOS nor the BSDs provide Linux's PR_SET_CHILD_SUBREAPER; teardown
	// snapshots the full descendant tree via `ps` before signaling the direct child
	// and sweeps both captured PIDs/PGIDs and any remaining descendants.
	return nil
}

func configureHerdrGuardSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func configureHerdrChildSysProcAttr(cmd *exec.Cmd, _ bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// listDescendantProcs leaves out the ps it runs, a child of this process too: a
// teardown that waits for the list to empty would always wait its full time.
func listDescendantProcs(rootPID int) []procTreeEntry {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	procs, _ := listDescendantProcsErr(ctx, rootPID)
	return procs
}

func listDescendantProcsErr(ctx context.Context, rootPID int) ([]procTreeEntry, error) {
	if rootPID <= 1 {
		return nil, errRootProcessNotFound
	}
	ps := exec.CommandContext(ctx, "ps", "-axo", "pid=,ppid=,pgid=,stat=")
	out, err := ps.Output()
	if err != nil {
		return nil, err
	}
	table := slices.DeleteFunc(parsePSProcTable(string(out)), func(p procTreeEntry) bool { return p.PID == ps.Process.Pid })
	desc, found := descendantsFromTableVerified(rootPID, table)
	if !found {
		return nil, errRootProcessNotFound
	}
	return desc, nil
}
