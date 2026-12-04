// map-check reads a project's system map (docs/map/): the neutral checks and submit's coupling rule.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
)

// suiteVersion is the agent-factory-tooling version in build info: the release tag in a released or `go install`
// binary, "(devel)" under `go run`, a pseudo-version for `go build` in a checkout, and "(devel)" again when there
// is no build info.
func suiteVersion(info *debug.BuildInfo, ok bool) string {
	if !ok || info.Main.Version == "" {
		return "(devel)"
	}
	return info.Main.Version
}

func versionLine() string {
	info, ok := debug.ReadBuildInfo()
	return fmt.Sprintf("map-check v%s (agent-factory-tooling %s)", Version, suiteVersion(info, ok))
}

const usage = "usage: map-check check | coupling --base REF | cards --json | lookup [--root DIR] PATH... | --version   (each takes --root DIR)"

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
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(errs)
	root := flags.String("root", ".", "repository root")
	base := flags.String("base", "", "coupling: the ref the branch is compared with")
	asJSON := flags.Bool("json", false, "cards: print JSON")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	code, err := dispatch(args[0], *root, *base, *asJSON, flags.Args(), out)
	if err != nil {
		fmt.Fprintf(errs, "map-check: %v\n", err)
		return 2
	}
	return code
}

func dispatch(command, root, base string, asJSON bool, paths []string, out io.Writer) (int, error) {
	switch command {
	case "check":
		return check(root, out)
	case "coupling":
		if base == "" {
			return 0, fmt.Errorf("coupling needs --base REF")
		}
		return coupling(root, base, out)
	case "lookup":
		return lookup(root, paths, out)
	case "cards":
		if !asJSON {
			return 0, fmt.Errorf("cards needs --json")
		}
		return 0, printCards(root, out)
	}
	return 0, fmt.Errorf("unknown command %q\n%s", command, usage)
}

func check(root string, out io.Writer) (int, error) {
	problems, err := mapProblems(root)
	if err != nil {
		return 0, err
	}
	for _, problem := range problems {
		fmt.Fprintf(out, "map: %s\n", problem)
	}
	fmt.Fprintf(out, "map: %d problem(s)\n", len(problems))
	if len(problems) > 0 {
		return 1, nil
	}
	return 0, nil
}

// coupling compares HEAD with base (no rename detection: a file moved out of a path counts as changed there).
func coupling(root, base string, out io.Writer) (int, error) {
	cards, err := loadCards(root)
	if err != nil {
		return 0, err
	}
	diff, err := exec.Command("git", "-C", root, "diff", "--name-only", "--no-renames", base+"...HEAD").Output()
	if err != nil {
		return 0, fmt.Errorf("git diff against %s failed: %w", base, err)
	}
	names := uncoupledCards(strings.Split(strings.TrimSpace(string(diff)), "\n"), cards)
	if len(names) == 0 {
		return 0, nil
	}
	fmt.Fprintf(out, "map: %s\n", refusal(names))
	return 1, nil
}

func printCards(root string, out io.Writer) error {
	cards, err := loadCards(root)
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(cards)
}
