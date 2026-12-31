//go:build !unix

package calico

import "os"

// ownedByMe: no owner to tell here; the other checks stand.
func ownedByMe(os.FileInfo) bool { return true }

// Fall back to the log's bytes and time when the file number isn't available.
func logFileID(os.FileInfo) (dev, ino uint64) { return 0, 0 }
