// changecheck fails a pull request that changes a tool's source without adding a change file for it.
//
// For each tool (a folder under cmd/) it hashes the tool's source (internal/sourcehash) at the merge-base of the base
// ref and HEAD, and at HEAD. A tool whose hash differs, or that did not exist at the merge-base, needs a file
// changes/<tool>/<name>.md added by the pull request. A change to a package several tools import changes every one of
// their hashes, so each is named.
//
//	go run ./internal/changecheck --base origin/main
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/sourcehash"
)

func main() {
	root := flag.String("root", ".", "repository root")
	base := flag.String("base", "", "the ref the pull request is compared with, e.g. origin/main")
	flag.Parse()
	if *base == "" {
		fmt.Fprintln(os.Stderr, "usage: changecheck --base REF [--root DIR]")
		os.Exit(2)
	}
	problems, err := run(*root, *base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "changecheck:", err)
		os.Exit(2)
	}
	for _, problem := range problems {
		fmt.Println("changecheck:", problem)
	}
	fmt.Printf("changecheck: %d problem(s)\n", len(problems))
	if len(problems) > 0 {
		os.Exit(1)
	}
}

func git(root string, args ...string) (string, error) {
	out, err := exec.Command("git", append([]string{"-C", root}, args...)...).Output()
	if err != nil {
		return "", fmt.Errorf("git %s failed: %w", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out)), nil
}

// toolHashes is the source hash of every tool under cmd/ in the checkout at root.
func toolHashes(root string) (map[string]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "cmd"))
	if os.IsNotExist(err) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	hashes := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() {
			if hashes[entry.Name()], err = sourcehash.Tool(root, entry.Name()); err != nil {
				return nil, err
			}
		}
	}
	return hashes, nil
}

// run gathers the facts at the edge (disk and git) and decides.
func run(root, base string) ([]string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	mergeBase, err := git(root, "merge-base", base, "HEAD")
	if err != nil {
		return nil, err
	}
	head, err := toolHashes(root)
	if err != nil {
		return nil, err
	}
	scratch, err := os.MkdirTemp("", "changecheck-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(scratch)
	checkout := filepath.Join(scratch, "base")
	if _, err := git(root, "worktree", "add", "--detach", checkout, mergeBase); err != nil {
		return nil, err
	}
	defer git(root, "worktree", "remove", "--force", checkout)
	before, err := toolHashes(checkout)
	if err != nil {
		return nil, err
	}
	added, err := git(root, "diff", "--name-only", "--diff-filter=A", base+"...HEAD")
	if err != nil {
		return nil, err
	}
	return decide(head, before, addedChangeFiles(strings.Split(added, "\n"))), nil
}

// addedChangeFiles are the tools that have a new file changes/<tool>/<name>.md among the added files.
func addedChangeFiles(added []string) map[string]bool {
	tools := map[string]bool{}
	for _, name := range added {
		parts := strings.Split(strings.TrimSpace(name), "/")
		if len(parts) == 3 && parts[0] == "changes" && strings.HasSuffix(parts[2], ".md") {
			tools[parts[1]] = true
		}
	}
	return tools
}

// decide names each tool that needs a change file and has none. head and before are source hashes by tool; a tool
// missing from before is new.
func decide(head, before map[string]string, added map[string]bool) []string {
	tools := make([]string, 0, len(head))
	for tool := range head {
		tools = append(tools, tool)
	}
	sort.Strings(tools)
	problems := []string{}
	for _, tool := range tools {
		if added[tool] {
			continue
		}
		old, existed := before[tool]
		switch {
		case !existed:
			problems = append(problems, fmt.Sprintf("%s: it is new, so changes/%s/<name>.md must be added", tool, tool))
		case old != head[tool]:
			problems = append(problems, fmt.Sprintf("%s: its source changed in this pull request, so changes/%s/<name>.md must be added", tool, tool))
		}
	}
	return problems
}
