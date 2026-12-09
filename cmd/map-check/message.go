package main

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// messageArgs are the arguments of `map-check message`. They are read by hand because `--commits` takes a
// revision list that may hold options of its own (`<sha> --not --remotes`), up to the next flag of ours.
type messageArgs struct {
	rules, root, file, branch string
	commits                   []string
	hasCommits                bool
}

var messageFlags = map[string]bool{"--rules": true, "--root": true, "--file": true, "--branch": true, "--commits": true}

func parseMessageArgs(args []string) (messageArgs, error) {
	parsed := messageArgs{root: "."}
	for i := 0; i < len(args); i++ {
		flag := args[i]
		if !messageFlags[flag] {
			return parsed, fmt.Errorf("message: unexpected argument %q\n%s", flag, messageUsage)
		}
		if flag == "--commits" {
			parsed.hasCommits = true
			for i+1 < len(args) && !messageFlags[args[i+1]] {
				i++
				parsed.commits = append(parsed.commits, args[i])
			}
			continue
		}
		if i+1 >= len(args) {
			return parsed, fmt.Errorf("message: %s needs a value", flag)
		}
		i++
		switch flag {
		case "--rules":
			parsed.rules = args[i]
		case "--root":
			parsed.root = args[i]
		case "--file":
			parsed.file = args[i]
		case "--branch":
			parsed.branch = args[i]
		}
	}
	switch {
	case parsed.rules == "":
		return parsed, fmt.Errorf("message needs --rules FILE")
	case (parsed.file == "") == !parsed.hasCommits:
		return parsed, fmt.Errorf("message needs --file MSG or --commits REV..., one of them")
	case parsed.hasCommits && len(parsed.commits) == 0:
		return parsed, fmt.Errorf("--commits needs at least one revision")
	}
	return parsed, nil
}

const messageUsage = "usage: map-check message --rules FILE [--root DIR] (--file MSG | --commits REV... --branch BRANCH)"

// message judges commit messages against the project's rules: the one about to be made (`--file`, the commit-msg
// hook) or the commits about to be pushed (`--commits`, the pre-push hook). It prints each refusal and returns 1.
func message(args []string, out io.Writer) (int, error) {
	parsed, err := parseMessageArgs(args)
	if err != nil {
		return 0, err
	}
	rules, err := loadCommitRules(parsed.rules)
	if err != nil {
		return 0, err
	}
	cards, err := loadCards(parsed.root)
	if err != nil {
		return 0, fmt.Errorf("the map: %w", err)
	}
	known := map[string]bool{}
	for _, card := range cards {
		known[card.Name] = true
	}
	var refused int
	if parsed.file != "" {
		refused, err = judgeFile(parsed, rules, known, out)
	} else {
		refused, err = judgeCommits(parsed, rules, known, out)
	}
	if err != nil {
		return 0, err
	}
	if refused > 0 {
		return 1, nil
	}
	return 0, nil
}

// judgeFile is the commit-msg mode: the message in the file, the staged changes, the checked-out branch, the
// merge in progress and the author git would record.
func judgeFile(a messageArgs, rules commitRules, cards map[string]bool, out io.Writer) (int, error) {
	text, err := os.ReadFile(a.file)
	if err != nil {
		return 0, err
	}
	s := subject{message: stripComments(string(text)), cards: cards}
	if s.branch, err = currentBranch(a.root); err != nil {
		return 0, err
	}
	merge, err := mergeInProgress(a.root)
	if err != nil {
		return 0, err
	}
	ident, err := gitOutput(a.root, "var", "GIT_AUTHOR_IDENT")
	if err != nil {
		return 0, err
	}
	agent := rules.agentAuthor.MatchString(identEmail(ident))
	if needsFiles(s, merge) {
		if s.changed, err = fileLines(a.root, "diff", "--cached", "--name-only", "--no-renames"); err != nil {
			return 0, err
		}
	}
	return report(out, "", judge(s, rules, merge, agent)), nil
}

// judgeCommits is the pre-push mode: each commit of the revision list from its own message, parents, author and
// diff, on the branch it is pushed to.
func judgeCommits(a messageArgs, rules commitRules, cards map[string]bool, out io.Writer) (int, error) {
	log, err := gitOutput(a.root, append([]string{"log", "--no-color", "--format=%x1e%H%x1f%P%x1f%ae%x1f%B"}, a.commits...)...)
	if err != nil {
		return 0, err
	}
	branch := strings.TrimPrefix(a.branch, "refs/heads/")
	refused := 0
	for _, record := range strings.Split(log, "\x1e")[1:] {
		fields := strings.SplitN(record, "\x1f", 4)
		if len(fields) != 4 {
			return 0, fmt.Errorf("git log gave an unreadable record")
		}
		hash, merge := fields[0], len(strings.Fields(fields[1])) > 1
		s := subject{message: strings.ReplaceAll(fields[3], "\r\n", "\n"), branch: branch, cards: cards}
		if needsFiles(s, merge) {
			if s.changed, err = fileLines(a.root, "diff-tree", "-r", "--root", "--no-commit-id", "--name-only", "--no-renames", hash); err != nil {
				return 0, err
			}
		}
		agent := rules.agentAuthor.MatchString(fields[2])
		refused += report(out, fmt.Sprintf("commit %.8s: %s", hash, firstLine(s.message)), judge(s, rules, merge, agent))
	}
	return refused, nil
}

// needsFiles is true when the commit's changed files matter: only rule (b) reads them, so a commit with no
// `Card-checked:` line, and a merge, never pay the diff.
func needsFiles(s subject, merge bool) bool {
	return !merge && len(trailerLines(s.message, "Card-checked")) > 0
}

// report prints a commit's findings (with a header naming the commit, when it has one) and returns their count.
func report(out io.Writer, header string, found []finding) int {
	if len(found) == 0 {
		return 0
	}
	if header != "" {
		fmt.Fprintf(out, "message: %s\n", header)
	}
	for _, f := range found {
		fmt.Fprintln(out, f)
	}
	return len(found)
}

var scissorsRe = regexp.MustCompile(`(?m)^# -{24} >8 -{24}\r?$`)

// stripComments is the message as git keeps it: nothing from the scissors line down (`commit -v`), no `#` line,
// LF newlines.
func stripComments(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if loc := scissorsRe.FindStringIndex(text); loc != nil {
		text = text[:loc[0]]
	}
	kept := []string{}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "#") {
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n")
}

// currentBranch is the checked-out branch, "" when HEAD is detached.
func currentBranch(root string) (string, error) {
	out, err := exec.Command("git", "-C", root, "symbolic-ref", "--short", "-q", "HEAD").Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
			return "", nil
		}
		return "", fmt.Errorf("git symbolic-ref failed: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}

// mergeInProgress asks git where this worktree keeps MERGE_HEAD: a linked worktree's `.git` is a file, so the
// path is never built by hand. git prints it relative to root unless it is absolute.
func mergeInProgress(root string) (bool, error) {
	path, err := gitOutput(root, "rev-parse", "--git-path", "MERGE_HEAD")
	if err != nil {
		return false, err
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	return exists(path), nil
}

var identEmailRe = regexp.MustCompile(`<([^<>]*)>`)

// identEmail is the address in `Name <email> time zone`, as `git var GIT_AUTHOR_IDENT` prints it.
func identEmail(ident string) string {
	if m := identEmailRe.FindStringSubmatch(ident); m != nil {
		return m[1]
	}
	return ""
}

func gitOutput(root string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s failed: %w", strings.Join(args, " "), err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func fileLines(root string, args ...string) ([]string, error) {
	out, err := gitOutput(root, args...)
	if err != nil || out == "" {
		return nil, err
	}
	return strings.Split(out, "\n"), nil
}
