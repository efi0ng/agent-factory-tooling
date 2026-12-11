//go:build windows

package local

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// detach gives the program a hidden console of its own, out of the starter's console and its Ctrl+C. Never
// DETACHED_PROCESS: a program with no console makes every console program it runs (hc, gh) open a visible window.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}

// noWindow starts a program this one runs with a hidden console, so no window flashes up when the starter has none (a
// Herdr tab, a detached watch).
func noWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW, HideWindow: true}
}
