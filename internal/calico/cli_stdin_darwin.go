//go:build darwin

package calico

import (
	"os"

	"golang.org/x/sys/unix"
)

// darwinFIONREAD is BSD/macOS FIONREAD (_IOR('f', 127, int) from <sys/filio.h>).
const darwinFIONREAD = 0x4004667f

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
		n, ioErr = unix.IoctlGetInt(int(fd), darwinFIONREAD)
	}); err != nil {
		return 0, false
	}
	if ioErr != nil {
		return 0, false
	}
	return n, true
}
