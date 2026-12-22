//go:build !linux && !darwin

package calico

import "os"

func filePendingReadBytes(*os.File) (int, bool) {
	return 0, false
}
