// dev-pod brings up, lists and drops a dev pod: a rented machine for one agent session, kept until dropped, idle or at
// the pool's cap. See README.md for the project file and the results.
//
//	dev-pod up --config F --plan P --harness claude|pi|opencode [--gpu] [--latest] [--json]
//	dev-pod drop --config F NAME [--force]
//	dev-pod list --config F [--json]
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/efi0ng/agent-factory-tooling/internal/devpod"
)

const usage = `usage: dev-pod up --config F --plan P --harness claude|pi|opencode [--gpu] [--latest] [--json]
       dev-pod drop --config F NAME [--force]
       dev-pod list --config F [--json]
       dev-pod --version`

// Exit statuses: what a caller that is a program needs to tell apart.
const (
	exitDone    = 0
	exitRefused = 1 // drop stopped for unpushed work, or because it cannot look
	exitUsage   = 2
	exitFailed  = 3
)

func main() { os.Exit(runMain(os.Args[1:], os.Stdout, os.Stderr)) }

// usageError is a wrong command line, as opposed to a command that failed.
type usageError string

func (e usageError) Error() string { return string(e) }

func runMain(args []string, out, errs io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errs, usage)
		return exitUsage
	}
	if args[0] == "--version" {
		fmt.Fprintln(out, versionLine())
		return exitDone
	}
	commands := map[string]func([]string, io.Writer) error{"up": upCommand, "drop": dropCommand, "list": listCommand}
	command, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(errs, "dev-pod: unknown command %q\n%s\n", args[0], usage)
		return exitUsage
	}
	err := command(args[1:], out)
	var bad usageError
	switch {
	case err == nil:
		return exitDone
	case errors.As(err, &bad):
		fmt.Fprintf(errs, "dev-pod: %v\n%s\n", err, usage)
		return exitUsage
	case devpod.IsRefused(err):
		fmt.Fprintf(errs, "dev-pod: %v\n", err)
		return exitRefused
	}
	fmt.Fprintf(errs, "dev-pod: %v\n", err)
	return exitFailed
}

func versionLine() string {
	info, ok := debug.ReadBuildInfo()
	suite := "(devel)"
	if ok && info.Main.Version != "" {
		suite = info.Main.Version
	}
	return fmt.Sprintf("dev-pod v%s (agent-factory-tooling %s)", Version, suite)
}

// parse reads a command's flags; every name in required must be given. It returns the arguments that are no flag.
func parse(name string, args []string, set func(*flag.FlagSet), required ...string) ([]string, error) {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	set(flags)
	if err := flags.Parse(args); err != nil {
		return nil, usageError(err.Error())
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	for _, r := range required {
		if !given[r] {
			return nil, usageError("--" + r + " is needed")
		}
	}
	return flags.Args(), nil
}
