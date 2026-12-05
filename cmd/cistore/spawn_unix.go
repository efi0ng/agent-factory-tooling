//go:build !windows

package main

import "syscall"

// detached makes the session outlive the call that starts it.
func detached() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
