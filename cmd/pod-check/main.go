// pod-check reads how busy a rented machine's host is: its load, its free CPUs, and how much slower the same CPU work
// runs on every usable CPU at once than on one. It prints one JSON line and decides nothing.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"time"
)

// suiteVersion is the agent-factory-tooling version in build info: the release tag in a released or `go install`
// binary, "(devel)" under `go run`, a pseudo-version for `go build` in a checkout, and "(devel)" when there is none.
func suiteVersion(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}
	return info.Main.Version
}

func versionLine() string {
	info, ok := debug.ReadBuildInfo()
	return fmt.Sprintf("pod-check v%s (agent-factory-tooling %s)", Version, suiteVersion(info, ok))
}

const usage = "usage: pod-check reading [--max-workers N] | --version"

// calibrationTarget is how long the single-worker run should take on a normal core.
const calibrationTarget = 2 * time.Second

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errs io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errs, usage)
		return 2
	}
	if args[0] == "--version" {
		fmt.Fprintln(out, versionLine())
		return 0
	}
	if args[0] != "reading" {
		fmt.Fprintf(errs, "pod-check: unknown command %q\n%s\n", args[0], usage)
		return 2
	}
	flags := flag.NewFlagSet("reading", flag.ContinueOnError)
	flags.SetOutput(errs)
	maxWorkers := flags.Int("max-workers", 0, "most workers for the CPU test (0: all usable CPUs)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	if *maxWorkers < 0 {
		fmt.Fprintln(errs, "pod-check: --max-workers must not be negative")
		return 2
	}
	facts, err := readMachine()
	if err != nil {
		fmt.Fprintf(errs, "pod-check: cannot read this machine: %v\n", err)
		return 1
	}
	workers := capWorkers(facts.Usable, *maxWorkers)
	single, parallel := cpuTest(workers, calibrate(calibrationTarget, time.Now), time.Now)
	return printReading(out, newReading(facts.HostCPUs, facts.Load, workers, single, parallel))
}

// capWorkers is the usable CPUs, held to `limit` when that is set (above 0).
func capWorkers(usable, limit int) int {
	if limit > 0 {
		return min(usable, limit)
	}
	return usable
}

func printReading(out io.Writer, reading Reading) int {
	if err := json.NewEncoder(out).Encode(reading); err != nil {
		return 1
	}
	return 0
}
