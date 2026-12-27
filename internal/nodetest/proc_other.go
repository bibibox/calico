//go:build !unix

package nodetest

import "os/exec"

type procGroupHandle struct{}

func killProcGroupByPID(pid int) error {
	return nil
}

func configureProcGroup(cmd *exec.Cmd) *procGroupHandle {
	cmd.WaitDelay = DefaultWaitDelay
	return &procGroupHandle{}
}

func (h *procGroupHandle) waitAndKill(cmd *exec.Cmd) error {
	return cmd.Wait()
}
