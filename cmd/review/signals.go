package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// stopContext ends on an interrupt, SIGTERM (what a closed console sends on Windows) or SIGHUP (a closed terminal on
// Linux and Mac): each is handled like Ctrl+C, so the lease is released before the process goes. A SIGPIPE is ignored
// where it exists, so a line said after the caller has died cannot end the run before its release.
func stopContext() (context.Context, context.CancelFunc) {
	ignoreBrokenPipe()
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}
