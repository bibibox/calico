//go:build unix

package calico

import (
	"errors"
	"syscall"
)

func processAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}

func getProcessGroup(pid int) int {
	if pid <= 0 {
		return 0
	}
	pgid, err := syscall.Getpgid(pid)
	if err != nil || pgid <= 0 {
		return 0
	}
	return pgid
}

func signalProcess(pid int, sig syscall.Signal) error {
	if pid <= 1 {
		return nil
	}
	err := syscall.Kill(pid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func signalProcessGroup(pgid int, sig syscall.Signal) error {
	if pgid <= 1 {
		return nil
	}
	err := syscall.Kill(-pgid, sig)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

func closeOnExecFD(fd int) {
	if fd >= 0 {
		syscall.CloseOnExec(fd)
	}
}

// reapOrphanZombies non-blockingly reaps any exited children reparented to this
// process (e.g. under Linux PR_SET_CHILD_SUBREAPER). Must only be called after
// the direct supervised child has already been waited on via cmd.Wait().
func reapOrphanZombies() {
	for {
		var ws syscall.WaitStatus
		pid, err := syscall.Wait4(-1, &ws, syscall.WNOHANG, nil)
		if pid <= 0 {
			if errors.Is(err, syscall.EINTR) {
				continue
			}
			return
		}
	}
}
