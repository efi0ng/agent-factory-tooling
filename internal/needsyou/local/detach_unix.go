//go:build !windows

package local

import (
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// noWindow is for Windows only: elsewhere a program it runs opens no window.
func noWindow(*exec.Cmd) {}
