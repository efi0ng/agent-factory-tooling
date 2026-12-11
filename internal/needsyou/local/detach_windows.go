//go:build windows

package local

import (
	"os/exec"
	"syscall"
)

// detachedProcess and newProcessGroup keep the program out of the starter's console and its Ctrl+C.
const (
	detachedProcess = 0x00000008
	newProcessGroup = 0x00000200
)

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | newProcessGroup, HideWindow: true}
}
