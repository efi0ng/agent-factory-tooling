package main

import (
	"fmt"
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
// paths, links.
func cardProblems(root string, cards []Card, indexed map[string]bool, want []string) []string {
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
	for _, card := range cards {
		problems = append(problems, card.ConflictMarkers()...)
		if !card.HasFrontMatter {
			problems = append(problems, fmt.Sprintf("%s has no front matter (paths)", card.Name))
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
	}
	return problems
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
	return append(configProblems, cardProblems(root, cards, indexed, want)...), nil
}
