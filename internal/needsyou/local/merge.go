package local

import (
	"slices"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Merged is the list the owner reads: every source's questions, with a PR on one line only. Offline says the service
// could not be reached and the list is the last one it gave, as of At.
type Merged struct {
	At      time.Time             `json:"at"`
	Offline bool                  `json:"offline,omitempty"`
	Error   string                `json:"error,omitempty"`
	Sources []needsyou.SourceView `json:"sources"`
}

// MergeSources makes each pull request one line: a PR that two computers send stays on the first source's list, and a
// PR a question of any source names (a manager agent asking about it) replaces the automatic line, so "wait" never sits beside
// "approve". It does not change its argument.
func MergeSources(sources []needsyou.SourceView) []needsyou.SourceView {
	asked := map[string]bool{} // PR numbers some question names
	for _, s := range sources {
		for _, q := range s.Questions {
			if q.Kind != needsyou.KindPR {
				for n := range prRefs(q.Question) {
					asked[n] = true
				}
			}
		}
	}
	seen := map[string]bool{}
	out := make([]needsyou.SourceView, 0, len(sources))
	for _, s := range sources {
		s.Questions = slices.Clone(s.Questions)
		s.Questions = slices.DeleteFunc(s.Questions, func(q needsyou.QuestionView) bool {
			if q.Kind != needsyou.KindPR {
				return false
			}
			dup := seen[q.Where]
			seen[q.Where] = true
			return dup || asked[prNumber(q.Question)]
		})
		out = append(out, s)
	}
	return out
}

// prNumber is the PR number a pr line's title names.
func prNumber(q needsyou.Question) string {
	if m := prRefRe.FindStringSubmatch(q.Title); m != nil {
		return m[1] + m[2]
	}
	return ""
}
