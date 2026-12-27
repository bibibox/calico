//go:build unix && !linux && !darwin && !freebsd && !netbsd && !openbsd && !dragonfly

package nodetest

func waitNoReap(pid int) bool {
	return false
}
