// review runs a code review of a branch on a leased pod and keeps its record. See README.md for the config and the
// result.
//
//	review run --config F --plan P --branch B --head SHA --prompt FILE --triage-prompt FILE --result FILE [--heartbeat FILE] [--trial]
//	review session --config F --plan P --branch B --head SHA --prompt FILE --result FILE [--heartbeat FILE] [--trial] [--after-arg ARG]...
//	review needed --base REF --exclude GLOBS --min-lines N [--repo DIR]
//	review rate --records DIR
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

const usage = `usage: review run --config F --plan P --branch B --head SHA --prompt FILE --triage-prompt FILE --result FILE [--heartbeat FILE] [--trial]
       review session --config F --plan P --branch B --head SHA --prompt FILE --result FILE [--heartbeat FILE] [--trial] [--after-arg ARG]...
       review needed --base REF --exclude GLOBS --min-lines N [--repo DIR]
       review rate --records DIR
       review --version`

func main() { os.Exit(runMain(os.Args[1:], os.Stdout, os.Stderr)) }

func runMain(args []string, out, errs io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(errs, usage)
		return run.ExitUsage
	}
	if args[0] == "--version" {
		fmt.Fprintln(out, versionLine())
		return 0
	}
	commands := map[string]func([]string, io.Writer, io.Writer) (int, error){"run": runCommand, "session": sessionCommand, "needed": neededCommand, "rate": rateCommand}
	command, ok := commands[args[0]]
	if !ok {
		fmt.Fprintf(errs, "review: unknown command %q\n%s\n", args[0], usage)
		return run.ExitUsage
	}
	code, err := command(args[1:], out, errs)
	if err != nil {
		var bad usageError
		if errors.As(err, &bad) {
			fmt.Fprintf(errs, "review: %v\n%s\n", err, usage)
			return run.ExitUsage
		}
		fmt.Fprintf(errs, "review: %v\n", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// usageError is a wrong command line, as opposed to a command that failed.
type usageError string

func (e usageError) Error() string { return string(e) }

func versionLine() string {
	info, ok := debug.ReadBuildInfo()
	suite := "(devel)"
	if ok && info.Main.Version != "" {
		suite = info.Main.Version
	}
	return fmt.Sprintf("review v%s (agent-factory-tooling %s)", Version, suite)
}

// parse reads a command's flags; every name in required must be given.
func parse(name string, args []string, errs io.Writer, set func(*flag.FlagSet), required ...string) error {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(errs)
	set(flags)
	if err := flags.Parse(args); err != nil {
		return usageError(err.Error())
	}
	given := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { given[f.Name] = true })
	for _, r := range required {
		if !given[r] {
			return usageError("--" + r + " is needed")
		}
	}
	return nil
}
