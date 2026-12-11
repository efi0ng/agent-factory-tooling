//go:build windows

package local

import (
	"context"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
)

// consoleProbe makes the test binary, run as a child, print its console window's handle instead of testing.
const consoleProbe = "NEEDS_YOU_CONSOLE_PROBE"

func TestMain(m *testing.M) {
	if os.Getenv(consoleProbe) == "1" {
		hwnd, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
		fmt.Print(hwnd)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A program needs-you runs (hc, gh) has no console window, whether the test runs in a console (the child would share
// it) or without one (the child would get a visible one of its own): VRL-1052.
func TestAProgramItRunsHasNoConsoleWindow(t *testing.T) {
	t.Setenv(consoleProbe, "1")
	r, err := ExecRunner{}.Run(context.Background(), os.Args[0])
	if err != nil || r.Code != 0 {
		t.Fatalf("the probe did not run: %v, %d, %s", err, r.Code, r.Err)
	}
	if got := strings.TrimSpace(string(r.Out)); got != "0" {
		t.Fatalf("the child has a console window (%s); it must have none", got)
	}
}
