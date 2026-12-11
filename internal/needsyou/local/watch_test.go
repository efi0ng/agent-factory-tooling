package local

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A watch ends when the program file it started from has been replaced, so the next start runs the new code; while
// the file is the same it goes on.
func TestAWatchEndsWhenItsProgramIsReplaced(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "needs-you")
	write(t, exe, "old")
	replaced := ExecutableReplaced(exe)
	r := newRig(t)
	done := make(chan struct{})
	go func() {
		r.s.Watch(context.Background(), 5*time.Millisecond, func(Merged) {}, replaced)
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("the watch ended while its program was unchanged")
	case <-time.After(150 * time.Millisecond):
	}
	next := exe + ".new"
	write(t, next, "new")
	if err := os.Rename(next, exe); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch kept running after its program was replaced")
	}
}
