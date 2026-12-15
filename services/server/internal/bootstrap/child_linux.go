//go:build linux

package bootstrap

import (
	"os/exec"
	"syscall"
)

func protectChild(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} }
