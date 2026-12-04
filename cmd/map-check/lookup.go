package main

import (
	"fmt"
	"io"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// lookup prints, for each path in request order, the cards whose paths cover it, "no card", or why coupling never
// asks a card for it. A directory also matches the cards whose paths lie inside it.
func lookup(root string, paths []string, out io.Writer) (int, error) {
	if len(paths) == 0 {
		return 0, fmt.Errorf("lookup needs at least one PATH\n%s", usage)
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return 0, err
	}
	names := make([]string, len(paths))
	for i, p := range paths {
		if names[i], err = repoPath(absRoot, p); err != nil {
			return 0, err
		}
	}
	cards, err := loadCards(root)
	if err != nil {
		return 0, err
	}
	for _, name := range names {
		fmt.Fprintf(out, "%s: %s\n", name, lookupAnswer(name, cards))
	}
	return 0, nil
}

// repoPath makes p a clean repo-relative path with "/" separators; a path outside the root is an error.
func repoPath(absRoot, p string) (string, error) {
	if filepath.IsAbs(p) {
		rel, err := filepath.Rel(absRoot, p)
		if err != nil {
			return "", fmt.Errorf("%s is outside %s", p, absRoot)
		}
		p = rel
	}
	clean := path.Clean(strings.ReplaceAll(filepath.ToSlash(p), `\`, "/"))
	if clean == ".." || strings.HasPrefix(clean, "../") || strings.HasPrefix(clean, "/") {
		return "", fmt.Errorf("%s is outside %s", p, absRoot)
	}
	return clean, nil
}

func lookupAnswer(name string, cards []Card) string {
	// The trailing slash lets a bare folder ("docs/map") match the same prefix its files do.
	if reason := exclusion(name + "/"); reason != "" {
		return "excluded (" + reason + ")"
	}
	found := []string{}
	for _, card := range cards {
		for _, cardPath := range card.Paths {
			if covers(cardPath, name) || insideDir(name, cardPath) {
				found = append(found, card.Name)
				break
			}
		}
	}
	if len(found) == 0 {
		return "no card"
	}
	sort.Strings(found)
	return strings.Join(found, ", ")
}

// insideDir is true when cardPath lies inside the directory dir ("." is the whole tree).
func insideDir(dir, cardPath string) bool {
	return dir == "." || strings.HasPrefix(strings.TrimRight(cardPath, "/"), dir+"/")
}
