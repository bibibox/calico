//go:build !unix

package calico

import "os"

func openRegularFileReadOnly(path string) (*os.File, error) {
	return os.Open(path)
}
