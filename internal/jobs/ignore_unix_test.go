//go:build !windows

package jobs_test

import (
	"os"
	"os/signal"
	"syscall"
)

// ignoreInterrupt makes a helper job survive the interrupt, as one that releases nothing would: only the kill ends it.
func ignoreInterrupt() { signal.Ignore(os.Interrupt, syscall.SIGTERM) }
