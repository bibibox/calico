//go:build linux

package calico

import (
	"os"

	"golang.org/x/sys/unix"
)

func filePendingReadBytes(f *os.File) (int, bool) {
	rc, err := f.SyscallConn()
	if err != nil {
		return 0, false
	}
	var (
		n     int
		ioErr error
	)
	if err := rc.Control(func(fd uintptr) {
		n, ioErr = unix.IoctlGetInt(int(fd), unix.TIOCINQ)
	}); err != nil {
		return 0, false
	}
	if ioErr != nil {
		return 0, false
	}
	return n, true
}
