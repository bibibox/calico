//go:build windows

package calico

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// Lock a single sentinel byte far past the short metadata header so contending
// processes can still read the holder PID from offset 0 on Windows where file
// locks are mandatory.
const hubLockWindowsOffset uint32 = 0x40000000

func tryLockHubFile(f *os.File) (bool, error) {
	var ov windows.Overlapped
	ov.Offset = hubLockWindowsOffset
	flags := uint32(windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY)
	err := windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &ov)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return false, nil
	}
	return false, err
}

func unlockHubFile(f *os.File) error {
	if f == nil {
		return nil
	}
	var ov windows.Overlapped
	ov.Offset = hubLockWindowsOffset
	return windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &ov)
}
