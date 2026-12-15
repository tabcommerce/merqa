//go:build !linux

package bootstrap

import "os/exec"

func protectChild(cmd *exec.Cmd) {}
