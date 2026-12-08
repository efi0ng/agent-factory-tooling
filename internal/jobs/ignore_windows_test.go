//go:build windows

package jobs_test

import "syscall"

// ignoreInterrupt makes a helper job survive Ctrl-Break, which the service sends first: a handler that says it handled
// the event. signal.Ignore does not stop Go's own handler from ending the process on Ctrl-Break.
func ignoreInterrupt() {
	handler := syscall.NewCallback(func(uint32) uintptr { return 1 })
	_, _, _ = syscall.NewLazyDLL("kernel32.dll").NewProc("SetConsoleCtrlHandler").Call(handler, 1)
}
