package main

import (
	"fmt"
	"os/exec"
	"path/filepath"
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

// badCommits are the hashes git does not know as commits (one cat-file call for all).
func badCommits(root string, hashes []string) (map[string]bool, error) {
	bad := map[string]bool{}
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
		return nil, fmt.Errorf("cannot run git: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	for i, hash := range hashes {
		if i >= len(lines) || !strings.Contains(lines[i], " commit ") {
			bad[hash] = true
		}
	}
	return bad, nil
}

// cardProblems: index and card shape. Every card indexed, every index link a card, front matter, sections,
// paths, links, verified.
func cardProblems(root string, cards []Card, indexed map[string]bool) ([]string, error) {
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
		if !equal(card.Sections, sections) {
			problems = append(problems, fmt.Sprintf("%s has the sections %s, not %s", card.Name, pyList(card.Sections), pyList(sections)))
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
	bad, err := badCommits(root, sorted)
	if err != nil {
		return nil, err
	}
	for _, card := range cards {
		if card.Verified != "" && bad[card.Verified] {
			problems = append(problems, fmt.Sprintf("%s: verified %s is not a commit", card.Name, card.Verified))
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
	return cardProblems(root, cards, indexed)
}
