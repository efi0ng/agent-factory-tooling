// soak-check refuses a branch whose "counted" files changed unless a record proves they were already tested as they are.
//
// The counted files are the --path set (an exact file, a directory prefix ending in "/", or a glob such as
// "ci/pod_*.sh"). When none changed between the merge base of --base and --head and --head, it exits 0. Otherwise a
// record covers the change when it is a JSON file on the git ref --records matching --glob, holds every --where
// key=value as a top-level string, names a commit in --commit-key that exists locally, and the counted files are
// identical (same git blob ids) at that commit and at --head. Records are read with git; nothing is checked out.
//
// Exit 0: nothing counted changed, or a record covers it. Exit 1: refused. Exit 2: usage or git error.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"runtime/debug"
	"strings"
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
	return fmt.Sprintf("soak-check v%s (agent-factory-tooling %s)", Version, suiteVersion(info, ok))
}

const usage = "usage: soak-check --base REF --path PATH... --records REF --glob GLOB [--head REF] [--where KEY=VALUE]... " +
	"[--commit-key KEY] [--root DIR] | --version"

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

type options struct {
	root, base, head, records, glob, commitKey string
	paths, where                               list
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, out, errs io.Writer) int {
	if len(args) == 1 && args[0] == "--version" {
		fmt.Fprintln(out, versionLine())
		return 0
	}
	var opt options
	flags := flag.NewFlagSet("soak-check", flag.ContinueOnError)
	flags.SetOutput(errs)
	flags.StringVar(&opt.root, "root", ".", "repository to read")
	flags.StringVar(&opt.base, "base", "", "the ref the branch is compared with")
	flags.StringVar(&opt.head, "head", "HEAD", "the branch's head")
	flags.StringVar(&opt.records, "records", "", "git ref that holds the records")
	flags.StringVar(&opt.glob, "glob", "", "which files of the records ref are records (path.Match; * stops at /)")
	flags.StringVar(&opt.commitKey, "commit-key", "commit", "record field naming the commit that was tested")
	flags.Var(&opt.paths, "path", "counted file, directory prefix ending in /, or glob (repeatable)")
	flags.Var(&opt.where, "where", "KEY=VALUE a record must hold (repeatable)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if opt.base == "" || opt.records == "" || opt.glob == "" || len(opt.paths) == 0 {
		fmt.Fprintln(errs, usage)
		return 2
	}
	verdict, err := check(opt)
	if err != nil {
		fmt.Fprintln(errs, "soak-check:", err)
		return 2
	}
	fmt.Fprintln(out, verdict.text)
	if verdict.refused {
		return 1
	}
	return 0
}

type verdict struct {
	text    string
	refused bool
}

func check(opt options) (verdict, error) {
	for _, pattern := range append([]string{opt.glob}, opt.paths...) {
		if _, err := path.Match(pattern, ""); err != nil {
			return verdict{}, fmt.Errorf("bad pattern %q: %w", pattern, err)
		}
	}
	where, err := parseWhere(opt.where)
	if err != nil {
		return verdict{}, err
	}
	head, err := git(opt.root, "rev-parse", "--verify", opt.head+"^{commit}")
	if err != nil {
		return verdict{}, fmt.Errorf("head %q is not a commit here: %w", opt.head, err)
	}
	mergeBase, err := git(opt.root, "merge-base", opt.base, head)
	if err != nil {
		return verdict{}, fmt.Errorf("no merge base between %q and %q (is the base ref fetched?): %w", opt.base, opt.head, err)
	}
	diff, err := git(opt.root, "diff", "--name-only", "--no-renames", mergeBase, head)
	if err != nil {
		return verdict{}, err
	}
	changed := []string{}
	for _, name := range strings.Split(diff, "\n") {
		if name != "" && counted(opt.paths, name) {
			changed = append(changed, name)
		}
	}
	if len(changed) == 0 {
		return verdict{text: "soak-check: no counted file changed since " + short(mergeBase)}, nil
	}
	listing := "soak-check: counted files changed since " + short(mergeBase) + ":\n  " + strings.Join(changed, "\n  ")

	if _, err := git(opt.root, "rev-parse", "--verify", "--quiet", opt.records+"^{commit}"); err != nil {
		return verdict{}, fmt.Errorf("the records ref %q does not exist here: fetch it first", opt.records)
	}
	records, err := readRecords(opt.root, opt.records, opt.glob)
	if err != nil {
		return verdict{}, err
	}
	headFiles, err := countedBlobs(opt.root, head, opt.paths)
	if err != nil {
		return verdict{}, err
	}
	for _, record := range records {
		if !record.holds(where) {
			continue
		}
		commit := record.fields[opt.commitKey]
		if commit == "" {
			continue
		}
		if _, err := git(opt.root, "rev-parse", "--verify", "--quiet", commit+"^{commit}"); err != nil {
			continue
		}
		files, err := countedBlobs(opt.root, commit, opt.paths)
		if err != nil {
			return verdict{}, err
		}
		if sameFiles(files, headFiles) {
			return verdict{text: listing + "\nsoak-check: covered by " + record.describe() +
				", tested at " + short(commit) + " with the same counted files"}, nil
		}
	}
	return verdict{refused: true, text: listing + "\nsoak-check: no record covers them (wanted " +
		strings.Join(opt.where, " ") + " at a commit with the same counted files)"}, nil
}

func parseWhere(items []string) (map[string]string, error) {
	where := map[string]string{}
	for _, item := range items {
		key, value, ok := strings.Cut(item, "=")
		if !ok || key == "" {
			return nil, errors.New("--where wants KEY=VALUE, got " + item)
		}
		where[key] = value
	}
	return where, nil
}

func short(commit string) string {
	if len(commit) > 8 {
		return commit[:8]
	}
	return commit
}

// counted reports whether file is in the counted set: an exact path, a directory prefix ending in "/", or a glob.
func counted(patterns []string, file string) bool {
	for _, pattern := range patterns {
		if strings.ContainsAny(pattern, "*?[") {
			if ok, _ := path.Match(pattern, file); ok {
				return true
			}
		} else if pattern == file || (strings.HasSuffix(pattern, "/") && strings.HasPrefix(file, pattern)) {
			return true
		}
	}
	return false
}
