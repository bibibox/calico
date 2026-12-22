//go:build !linux && !darwin

package calico

import "os"

func makeRawInput(f *os.File) (restore func(), ok bool) {
	return func() {}, false
}
