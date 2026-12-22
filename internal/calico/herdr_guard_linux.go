//go:build linux

package calico

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
)

// linuxPRSetChildSubreaper is PR_SET_CHILD_SUBREAPER from <linux/prctl.h>.
// Making the isolated guard process a child subreaper ensures any grandchild
// spawned by herdr (including PTY shells that call setsid and spawn coding
// agents) is reparented back to the guard rather than PID 1, so the guard can
// guarantee zero surviving orphan processes on teardown.
const linuxPRSetChildSubreaper = 36

func enableChildSubreaper() error {
	_, _, errno := syscall.Syscall(syscall.SYS_PRCTL, linuxPRSetChildSubreaper, 1, 0)
	if errno != 0 {
		return errno
	}
	return nil
}

func configureHerdrGuardSysProcAttr(cmd *exec.Cmd) {
	// Place the guard in its own process group so killing the parent's process
	// group does not SIGKILL the guard before it completes graceful + tree-kill
	// teardown of herdr and its PTY descendants. Parent death is detected
	// immediately via kernel-closed pipe EOF and parent-PID polling.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func configureHerdrChildSysProcAttr(cmd *exec.Cmd, withParentDeathSig bool) {
	attr := &syscall.SysProcAttr{Setpgid: true}
	if withParentDeathSig {
		// Safety net if the guard itself is ever SIGKILLed directly.
		// Callers using withParentDeathSig=true must call Start() on a locked
		// OS thread that outlives the child so Go thread exits cannot fire early.
		attr.Pdeathsig = syscall.SIGTERM
	}
	cmd.SysProcAttr = attr
}

func listDescendantProcs(rootPID int) []procTreeEntry {
	if rootPID <= 1 {
		return nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	table := make([]procTreeEntry, 0, len(entries))
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		if _, err := strconv.Atoi(de.Name()); err != nil {
			continue
		}
		raw, err := os.ReadFile(filepath.Join("/proc", de.Name(), "stat"))
		if err != nil {
			continue
		}
		pid, ppid, pgrp, state, ok := parseLinuxProcStat(string(raw))
		if !ok || state == 'Z' || state == 'X' || state == 'x' {
			continue
		}
		table = append(table, procTreeEntry{PID: pid, PPID: ppid, PGID: pgrp})
	}
	return descendantsFromTable(rootPID, table)
}
