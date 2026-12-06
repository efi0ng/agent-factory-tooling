// Package findings is the file the review harness writes (findings.json) and the rule that turns its correctness
// findings into confirmed or unconfirmed ones.
package findings

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/review/triage"
)

// Schema is told to the harness with the path to write; the README documents it. Every claim has a "how"; a shown claim's names what shows it.
const Schema = `{"evidence": [{"claim": "...", "shown": true, "how": "what shows it"}, {"claim": "...", "shown": false, "how": "what is missing"}],
 "correctness": [{"id": "c1", "title": "...", "test": "<the catching test's id as the test runner names it>", "evidence": "..."}],
 "push_back": [{"point": "...", "evidence": "..."}]}`

// Form is told to the harness after the schema: what each text holds and what it leaves out. The keys do not change.
const Form = `Keep each text short and as data:
- evidence: every claim has a "how". For a claim the branch's own tests or runs show ("shown": true), "how" names what shows it, as data on one line: the test id or the command and its result, or the path and line; no sentence of reasoning, no account of how you worked. For a claim not shown, "how" is one sentence on what is missing.
- correctness: "title" is the defect as one claim in one sentence. "evidence" is references with their result in a few words, one a line (path and line, command and result), never a retelling or your reasoning.
- push_back: "point" is four lines: first a summary, a label of a few words that names what is claimed, like a heading (a phrase, usually no verb); it must stand alone for a reader who sees nothing else and must not soften the claim; then the claim in one sentence; "Cost if left:" one sentence; "Change:" one sentence. "evidence" is references with their result as above.
- A line the prompt asks to lead a title or a point comes first, before the summary.
- Say nothing of how you worked.`

// File is findings.json.
type File struct {
	Evidence    []Evidence    `json:"evidence"`
	Correctness []Correctness `json:"correctness"`
	PushBack    []PushBack    `json:"push_back"`
}

// Evidence is one claim of the plan's evidence plan: shown by the branch's own tests and runs, or not.
type Evidence struct {
	Claim string `json:"claim"`
	Shown bool   `json:"shown"`
	How   string `json:"how,omitempty"` // what shows a shown claim, or what is missing; optional so an older file still parses
}

// Correctness is a suspected defect and the catching test that would show it.
type Correctness struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Test     string `json:"test"`
	Evidence string `json:"evidence"`
}

// PushBack is a choice that looks wrong, with its evidence.
type PushBack struct {
	Point    string `json:"point"`
	Evidence string `json:"evidence"`
}

// Parse reads findings.json; text that is not that file is an error, an empty one is no findings.
func Parse(text string) (File, error) {
	var f File
	if strings.TrimSpace(text) == "" {
		return f, nil
	}
	err := json.Unmarshal([]byte(text), &f)
	return f, err
}

// Confirmed is a correctness finding whose catching test failed and was judged a code bug.
type Confirmed struct {
	Correctness
	Why string `json:"verdict"` // the triage's evidence
}

// Unconfirmed is a correctness finding that is not shown, and why.
type Unconfirmed struct {
	Correctness
	Why string `json:"why"`
}

// Judge splits the correctness findings. Confirmed only when the finding's test failed and the triage called it a code
// bug; a finding with no test, a passing test, a wrong-test or missing verdict is unconfirmed. A triage pass that
// edited the repository has no code bugs (its note stands for every failure), so nothing is confirmed by it.
func Judge(found []Correctness, failed []string, t triage.Result) (confirmed []Confirmed, unconfirmed []Unconfirmed) {
	for _, c := range found {
		test := strings.TrimSpace(c.Test)
		switch {
		case test == "":
			unconfirmed = append(unconfirmed, Unconfirmed{c, "no test was written"})
		case !slices.Contains(failed, test):
			unconfirmed = append(unconfirmed, Unconfirmed{c, "its test passed or did not run"})
		default:
			if v, ok := find(t.CodeBugs, test); ok {
				confirmed = append(confirmed, Confirmed{c, v})
			} else if _, ok := find(t.Wrong, test); ok {
				unconfirmed = append(unconfirmed, Unconfirmed{c, "its test was judged wrong"})
			} else {
				unconfirmed = append(unconfirmed, Unconfirmed{c, "its failure was not judged" + noteOf(t)})
			}
		}
	}
	return
}

func noteOf(t triage.Result) string {
	if t.Note == "" {
		return ""
	}
	return " (" + t.Note + ")"
}

func find(vs []triage.Verdict, test string) (string, bool) {
	for _, v := range vs {
		if v.Test == test {
			return v.Text, true
		}
	}
	return "", false
}
