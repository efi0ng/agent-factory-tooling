// Package pytest reads a test run's output as pytest prints it with -rfE: the counts, the failed tests' ids and the
// failures' text.
package pytest

import (
	"regexp"
	"strings"
)

// FailureOutputLimit is how much failure text a result keeps.
const FailureOutputLimit = 3000

var (
	inRe    = regexp.MustCompile(` in [\d.]+s`)
	countRe = regexp.MustCompile(`(\d+) (passed|failed|errors?)`)
)

// Counts is passed and failed (errors count as failed) from the last summary line; 0, 0 when no test ran.
func Counts(out string) (passed, failed int) {
	lines := strings.Split(out, "\n")
	last := ""
	for i := len(lines) - 1; i >= 0; i-- {
		if inRe.MatchString(lines[i]) {
			last = lines[i]
			break
		}
	}
	for _, m := range countRe.FindAllStringSubmatch(last, -1) {
		n := 0
		for _, c := range m[1] {
			n = n*10 + int(c-'0')
		}
		if m[2] == "passed" {
			passed += n
		} else {
			failed += n
		}
	}
	return
}

// Failed is the ids the short test summary names as failed or errored, in order, each once. Lines above the summary
// (captured logs can start "ERROR ") are never read as failures; output with no summary is read whole.
func Failed(out string) []string {
	lines := strings.Split(out, "\n")
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, "=") && strings.Contains(l, "short test summary info") {
			start = i
			break
		}
	}
	if start >= 0 {
		end := len(lines)
		for i := start + 1; i < len(lines); i++ {
			if strings.HasPrefix(lines[i], "=") {
				end = i
				break
			}
		}
		lines = lines[start+1 : end]
	}
	seen := map[string]bool{}
	var ids []string
	for _, l := range lines {
		kind, rest, _ := strings.Cut(l, " ")
		if kind != "FAILED" && kind != "ERROR" || rest == "" {
			continue
		}
		id, _, _ := strings.Cut(rest, " - ")
		if id = strings.TrimSpace(id); !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return ids
}

// FailureOutput is the FAILURES section (cut to limit bytes), or the output's tail when pytest failed without one.
func FailureOutput(out string, limit int) string {
	start := strings.Index(out, " FAILURES ")
	section := out
	if start < 0 {
		if len(out) > limit {
			section = out[len(out)-limit:]
		}
	} else {
		section = out[start:]
		if end := strings.Index(section, " short test summary info "); end > 0 {
			section = section[:end]
		}
	}
	if len(section) > limit {
		return strings.TrimRight(section[:limit], " \n") + "\n... (cut; the whole output is in the record)"
	}
	return section
}
