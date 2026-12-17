//go:build unix

package main

import (
	"os/exec"
	"syscall"
)

func isolateCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}
