// Package interrupt is the context a command runs under: it ends when the user or the system asks the process to stop.
package interrupt

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// Context ends on an interrupt, SIGTERM (what a closed console sends on Windows) or SIGHUP (a closed terminal on
// Linux and Mac): each is handled like Ctrl+C, so the lease is released before the process goes. A SIGPIPE is ignored
// where it exists, so a line said after the caller has died cannot end the run before its release.
func Context() (context.Context, context.CancelFunc) {
	ignoreBrokenPipe()
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}
