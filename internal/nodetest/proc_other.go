//go:build !unix

package nodetest

import "os/exec"

func configureProcGroup(cmd *exec.Cmd) {
	cmd.WaitDelay = DefaultWaitDelay
}
