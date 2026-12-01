package main

import (
	"flag"
	"fmt"
	"io"
	"os/exec"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/review/needed"
)

// neededCommand prints "yes N" or "no N": whether the branch's diff against base adds at least min-lines lines of code.
func neededCommand(args []string, out, errs io.Writer) (int, error) {
	var base, exclude, repo string
	var min int
	if err := parse("needed", args, errs, func(f *flag.FlagSet) {
		f.StringVar(&base, "base", "", "the ref the branch is compared with (its merge base with HEAD)")
		f.StringVar(&exclude, "exclude", "", "comma-separated patterns of files that are not code")
		f.IntVar(&min, "min-lines", 0, "added code lines that make a review needed")
		f.StringVar(&repo, "repo", ".", "the repository")
	}, "base", "min-lines"); err != nil {
		return 0, err
	}
	stat, err := exec.Command("git", "-C", repo, "diff", "--numstat", base+"...HEAD").Output()
	if err != nil {
		return 1, fmt.Errorf("git diff against %s failed: %w", base, err)
	}
	var patterns []string
	for _, p := range strings.Split(exclude, ",") {
		if p = strings.TrimSpace(p); p != "" {
			patterns = append(patterns, p)
		}
	}
	count := needed.Count(string(stat), patterns)
	answer := "no"
	if needed.Needed(count, min) {
		answer = "yes"
	}
	fmt.Fprintf(out, "%s %d\n", answer, count)
	return 0, nil
}
