//go:build !unix

package calico

import "os/exec"

func configureCLIProcGroup(cmd *exec.Cmd) {}
