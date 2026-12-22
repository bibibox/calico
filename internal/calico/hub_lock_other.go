//go:build !unix && !windows

package calico

import "os"

func tryLockHubFile(_ *os.File) (bool, error) { return true, nil }
func unlockHubFile(_ *os.File) error          { return nil }
