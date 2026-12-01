// Package needed decides whether a branch changes enough code to be worth a review: the lines it adds to files that
// are code, counted against a minimum. Deleting code alone never needs one.
package needed

import (
	"path"
	"strconv"
	"strings"
)

// Count is the added lines of `git diff --numstat` output that belong to files no exclude pattern names. A pattern
// ending in "/" excludes a folder from the root; one with no "/" is matched against the file's name; any other is
// matched against the whole path. Binary files (numstat prints "-") add nothing.
func Count(numstat string, exclude []string) int {
	total := 0
	for _, line := range strings.Split(numstat, "\n") {
		f := strings.Split(line, "\t")
		if len(f) < 3 {
			continue
		}
		added, err := strconv.Atoi(f[0])
		if err != nil || excluded(f[2], exclude) {
			continue
		}
		total += added
	}
	return total
}

func excluded(file string, patterns []string) bool {
	for _, p := range patterns {
		var hit bool
		switch {
		case strings.HasSuffix(p, "/"):
			hit = strings.HasPrefix(file, p)
		case !strings.Contains(p, "/"):
			hit, _ = path.Match(p, path.Base(file))
		default:
			hit, _ = path.Match(p, file)
		}
		if hit {
			return true
		}
	}
	return false
}

// Needed is whether count lines reach the minimum.
func Needed(count, min int) bool { return count >= min }
