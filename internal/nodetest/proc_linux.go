//go:build linux

package nodetest

import "golang.org/x/sys/unix"

func waitNoReap(pid int) bool {
	var si unix.Siginfo
	for {
		err := unix.Waitid(unix.P_PID, pid, &si, unix.WEXITED|unix.WNOWAIT, nil)
		if err == unix.EINTR {
			continue
		}
		return err == nil
	}
}
