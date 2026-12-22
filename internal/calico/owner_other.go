//go:build !unix

package calico

import "os"

// ownedByMe: no owner to tell here; the other checks stand.
func ownedByMe(os.FileInfo) bool { return true }
