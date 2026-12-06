//go:build !windows

package main

import (
	"os"
	"syscall"
	"testing"
	"time"
)

// Claim: SIGTERM and SIGHUP end the run's context as an interrupt does, and a SIGPIPE neither ends it nor the process.
func TestSIGTERMAndSIGHUPEndTheRunLikeAnInterruptAndSIGPIPEDoesNot(t *testing.T) {
	ctx, stop := stopContext()
	defer stop()
	if err := syscall.Kill(os.Getpid(), syscall.SIGPIPE); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() != nil {
		t.Fatal("a SIGPIPE ended the run")
	}
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP} {
		ctx, stop := stopContext()
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			t.Fatal(err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(10 * time.Second):
			t.Fatalf("%v did not end the run", sig)
		}
		stop()
	}
}
