package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// pyList formats names as a bracketed list of quoted strings, the way messages have always shown them.
func pyList(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quote := "'"
		if strings.Contains(name, "'") && !strings.Contains(name, `"`) {
			quote = `"`
		}
		quoted[i] = quote + name + quote
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

const (
	notACommit    = "is not a commit"
	notOnBranch   = "is not on this branch (not an ancestor of HEAD)"
	gitRunFailure = "cannot run git: %w"
)

// unacceptableCommits maps each hash that cannot be a card's verified commit to why: git does not know it as a
// commit, or it is not HEAD or an ancestor of it (e.g. amended or rebased away). Two git calls for all hashes:
// cat-file resolves them to full ids, rev-list HEAD lists the ids on this branch.
func unacceptableCommits(root string, hashes []string) (map[string]string, error) {
	bad := map[string]string{}
	if len(hashes) == 0 {
		return bad, nil
	}
	var input strings.Builder
	for _, hash := range hashes {
		fmt.Fprintf(&input, "%s^{commit}\n", hash)
	}
	cmd := exec.Command("git", "-C", root, "cat-file", "--batch-check")
	cmd.Stdin = strings.NewReader(input.String())
	out, err := cmd.Output()
	if _, isExit := err.(*exec.ExitError); err != nil && !isExit {
		return nil, fmt.Errorf(gitRunFailure, err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	ids := map[string]string{}
	for i, hash := range hashes {
		if i >= len(lines) || !strings.Contains(lines[i], " commit ") {
			bad[hash] = notACommit
			continue
		}
		ids[hash] = strings.Fields(lines[i])[0]
	}
	if len(ids) == 0 {
		return bad, nil
	}
	// A failing rev-list (no HEAD yet) leaves the set empty: nothing is on the branch.
	history, err := exec.Command("git", "-C", root, "rev-list", "HEAD").Output()
	if _, isExit := err.(*exec.ExitError); err != nil && !isExit {
		return nil, fmt.Errorf(gitRunFailure, err)
	}
	onBranch := map[string]bool{}
	for _, id := range strings.Fields(string(history)) {
		onBranch[id] = true
	}
	for hash, id := range ids {
		if !onBranch[id] {
			bad[hash] = notOnBranch
		}
	}
	return bad, nil
}

// withRetired is want with the retired section before Gotchas when the card has it.
func withRetired(want, have []string) []string {
	if !slices.Contains(have, retiredSection) {
		return want
	}
	out := []string{}
	for _, name := range want {
		if name == "Gotchas" {
			out = append(out, retiredSection)
		}
		out = append(out, name)
	}
	return out
}

// cardProblems: index and card shape. Every card indexed, every index link a card, front matter, sections,
// paths, links, verified.
func cardProblems(root string, cards []Card, indexed map[string]bool, want []string) ([]string, error) {
	folder := filepath.Join(root, mapDir)
	problems := []string{}
	linked := make([]string, 0, len(indexed))
	for name := range indexed {
		linked = append(linked, name)
	}
	sort.Strings(linked)
	for _, name := range linked {
		if !exists(filepath.Join(folder, name)) {
			problems = append(problems, fmt.Sprintf("the index links to %s, which does not exist", name))
		}
	}
	for _, card := range cards {
		if !indexed[card.Name] {
			problems = append(problems, fmt.Sprintf("%s is not in the index (docs/map/README.md)", card.Name))
		}
	}
	hashes := map[string]bool{}
	for _, card := range cards {
		problems = append(problems, card.ConflictMarkers()...)
		if !card.HasFrontMatter {
			problems = append(problems, fmt.Sprintf("%s has no front matter (paths, verified)", card.Name))
			continue
		}
		if expected := withRetired(want, card.Sections); !equal(card.Sections, expected) {
			problems = append(problems, fmt.Sprintf("%s has the sections %s, not %s", card.Name, pyList(card.Sections), pyList(expected)))
		}
		for _, name := range card.empty {
			problems = append(problems, fmt.Sprintf("%s: section %s is empty", card.Name, name))
		}
		if len(card.Paths) == 0 {
			problems = append(problems, fmt.Sprintf("%s lists no paths", card.Name))
		}
		for _, path := range card.Paths {
			if !exists(filepath.Join(root, path)) {
				problems = append(problems, fmt.Sprintf("%s: path %s does not exist", card.Name, path))
			}
		}
		for _, link := range card.Links() {
			if !exists(filepath.Join(folder, link)) {
				problems = append(problems, fmt.Sprintf("%s: link %s does not exist", card.Name, link))
			}
		}
		if card.Verified == "" {
			problems = append(problems, fmt.Sprintf("%s: verified is missing", card.Name))
		} else {
			hashes[card.Verified] = true
		}
		if n := card.VerifiedCount(); n > 1 {
			problems = append(problems, fmt.Sprintf("%s: verified appears %d times (one is allowed)", card.Name, n))
		}
	}
	sorted := make([]string, 0, len(hashes))
	for hash := range hashes {
		sorted = append(sorted, hash)
	}
	sort.Strings(sorted)
	bad, err := unacceptableCommits(root, sorted)
	if err != nil {
		return nil, err
	}
	for _, card := range cards {
		if why, refused := bad[card.Verified]; card.Verified != "" && refused {
			problems = append(problems, fmt.Sprintf("%s: verified %s %s", card.Name, card.Verified, why))
		}
	}
	return problems, nil
}

func mapProblems(root string) ([]string, error) {
	cards, err := loadCards(root)
	if err != nil {
		return nil, err
	}
	indexed, err := indexLinks(root)
	if err != nil {
		return nil, err
	}
	want, configProblems, err := loadConfig(root)
	if err != nil {
		return nil, err
	}
	found, err := cardProblems(root, cards, indexed, want)
	return append(configProblems, found...), err
}
