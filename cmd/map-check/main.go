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

const usage = "usage: map-check check | coupling --base REF | cards --json | queue [--count N] [--json] | lookup [--root DIR] PATH... | message --rules FILE (--file MSG | --commits REV... --branch B) | --version   (each takes --root DIR)"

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
	if args[0] == "message" {
		code, err := message(args[1:], out)
		if err != nil {
			fmt.Fprintf(errs, "map-check: %v\n", err)
			return 2
		}
		return code
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(errs)
	root := flags.String("root", ".", "repository root")
	base := flags.String("base", "", "coupling: the ref the branch is compared with")
	asJSON := flags.Bool("json", false, "cards, queue: print JSON")
	count := flags.Int("count", 0, "queue: list this many cards (0 lists all)")
	if err := flags.Parse(args[1:]); err != nil {
		return 2
	}
	code, err := dispatch(args[0], *root, *base, *asJSON, *count, flags.Args(), out)
	if err != nil {
		fmt.Fprintf(errs, "map-check: %v\n", err)
		return 2
	}
	return code
}

func dispatch(command, root, base string, asJSON bool, count int, paths []string, out io.Writer) (int, error) {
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
	case "queue":
		return 0, printQueue(root, count, asJSON, out)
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

// coupling compares HEAD with base (no rename detection: a file moved out of a path counts as changed there). A
// card the branch did not edit still passes when a commit in base..HEAD checked it with a `Card-checked:` line.
func coupling(root, base string, out io.Writer) (int, error) {
	cards, err := loadCards(root)
	if err != nil {
		return 0, err
	}
	diff, err := exec.Command("git", "-C", root, "diff", "--name-only", "--no-renames", base+"...HEAD").Output()
	if err != nil {
		return 0, fmt.Errorf("git diff against %s failed: %w", base, err)
	}
	checked, lineProblems, err := cardChecks(root, base, cards)
	if err != nil {
		return 0, err
	}
	names := []string{}
	for _, name := range uncoupledCards(strings.Split(strings.TrimSpace(string(diff)), "\n"), cards) {
		if !checked[name] {
			names = append(names, name)
		}
	}
	for _, problem := range lineProblems {
		fmt.Fprintf(out, "map: %s\n", problem)
	}
	if len(names) > 0 {
		fmt.Fprintf(out, "map: %s\n", refusal(names))
	}
	if len(names)+len(lineProblems) > 0 {
		return 1, nil
	}
	return 0, nil
}

// cardChecks are the cards named by `Card-checked:` lines in base..HEAD, and a problem for each line that names
// no card. Whether a checked card's paths are touched is the caller's: a line for an untouched card changes nothing.
func cardChecks(root, base string, cards []Card) (map[string]bool, []string, error) {
	log, err := commitLog(root, base+"..HEAD")
	if err != nil {
		return nil, nil, err
	}
	isCard := map[string]bool{}
	for _, card := range cards {
		isCard[card.Name] = true
	}
	checked := map[string]bool{}
	problems := []string{}
	for _, c := range log {
		for _, value := range trailerValues(c.message, "Card-checked") {
			if name, ok := cardName(value); ok && isCard[name] {
				checked[name] = true
			} else {
				problems = append(problems, fmt.Sprintf("commit %.8s: `Card-checked: %s` names no card (use docs/map/<card>.md)", c.hash, value))
			}
		}
	}
	return checked, problems, nil
}

func printCards(root string, out io.Writer) error {
	cards, err := loadCards(root)
	if err != nil {
		return err
	}
	if err := withReviews(root, cards); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(cards)
}

// printQueue lists the audit order, the first count cards of it when count is above 0.
func printQueue(root string, count int, asJSON bool, out io.Writer) error {
	queue, err := auditQueue(root)
	if err != nil {
		return err
	}
	if count > 0 && count < len(queue) {
		queue = queue[:count]
	}
	if asJSON {
		return json.NewEncoder(out).Encode(queue)
	}
	for _, entry := range queue {
		if entry.Reviewed == nil {
			fmt.Fprintf(out, "%s\tnever reviewed\n", entry.Name)
		} else {
			fmt.Fprintf(out, "%s\treviewed %s\n", entry.Name, entry.Reviewed.Date.Format("2006-01-02"))
		}
	}
	return nil
}
