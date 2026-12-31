//go:build unix

package calico

import (
	"os"
	"syscall"
)

// ownedByMe: fi is this user's.
func ownedByMe(fi os.FileInfo) bool {
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}

// logFileID distinguishes a replacement even after a reader is evicted.
func logFileID(fi os.FileInfo) (dev, ino uint64) {
	st, _ := fi.Sys().(*syscall.Stat_t)
	if st == nil {
		return 0, 0
	}
	return uint64(st.Dev), uint64(st.Ino)
}
