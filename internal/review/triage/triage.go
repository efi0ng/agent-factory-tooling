// Package triage reads the second pass's verdicts against the failing tests: each failure is a code bug (with
// evidence), a wrong test (with the reason) or untriaged. A failure is never guessed.
package triage

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Verdict words.
const (
	CodeBug   = "code_bug"
	WrongTest = "wrong_test"
	Undecided = "undecided"
)

// ReasonLimit is how much of a verdict's text a result keeps.
const ReasonLimit = 300

// Statuses.
const (
	NotNeeded = "not_needed"
	Triaged   = "triaged"
	Untriaged = "untriaged"
)

// Verdict is one valid verdict.
type Verdict struct {
	Test string `json:"test"`
	Text string `json:"text"`
}

// Result is what the pass decided.
type Result struct {
	Status    string    `json:"status"`
	Note      string    `json:"note,omitempty"` // why the pass decided nothing, or not everything
	CodeBugs  []Verdict `json:"code_bugs"`
	Wrong     []Verdict `json:"wrong"`
	Untriaged []string  `json:"untriaged"`
	Undecided []Verdict `json:"undecided,omitempty"` // untriaged tests the pass could not decide, with what it could not check
	Unlisted  int       `json:"unlisted"`            // failures the test run counted but its summary did not name
}

// UntriagedCount is the failures with no verdict, listed or not.
func (r Result) UntriagedCount() int { return len(r.Untriaged) + r.Unlisted }

type entry struct {
	Test     string `json:"test"`
	Verdict  string `json:"verdict"`
	Evidence string `json:"evidence"`
	Reason   string `json:"reason"`
}

// Of reads the verdicts file's text against the failed tests. count is how many failures the test run reported; those
// beyond the ids found are unlisted, untriaged too. A note (the pass failed, edited the repository, was cut) stands for
// every failure with no verdict and means the file is not read.
func Of(failed []string, verdicts, note string, count int) Result {
	r := Result{CodeBugs: []Verdict{}, Wrong: []Verdict{}, Untriaged: []string{}, Unlisted: max(count-len(failed), 0)}
	var entries []entry
	if len(failed) > 0 && note == "" {
		var wrapped struct {
			Verdicts []entry `json:"verdicts"`
		}
		if err := json.Unmarshal([]byte(verdicts), &entries); err != nil {
			if json.Unmarshal([]byte(verdicts), &wrapped) == nil {
				entries = wrapped.Verdicts
			} else if strings.TrimSpace(verdicts) != "" {
				note = "the verdicts file is not valid JSON"
			}
		}
		if len(entries) == 0 && note == "" {
			note = "the pass wrote no verdicts"
			if strings.TrimSpace(verdicts) != "" {
				note = "the verdicts file has no entries"
			}
		}
	}
	if r.Unlisted > 0 && note == "" {
		note = fmt.Sprintf("the test run reported %d failed but its summary named %d", count, len(failed))
	}
	first := map[string]entry{}
	for _, e := range entries {
		if _, ok := first[strings.TrimSpace(e.Test)]; !ok {
			first[strings.TrimSpace(e.Test)] = e
		}
	}
	for _, test := range failed {
		e := first[test]
		text := e.Evidence
		if text == "" {
			text = e.Reason
		}
		if text = strings.Join(strings.Fields(text), " "); len(text) > ReasonLimit {
			text = text[:ReasonLimit]
		}
		switch {
		case e.Verdict == CodeBug && text != "":
			r.CodeBugs = append(r.CodeBugs, Verdict{test, text})
		case e.Verdict == WrongTest && text != "":
			r.Wrong = append(r.Wrong, Verdict{test, text})
		default:
			r.Untriaged = append(r.Untriaged, test)
			if e.Verdict == Undecided && text != "" {
				r.Undecided = append(r.Undecided, Verdict{test, text})
			}
		}
	}
	switch {
	case len(failed) == 0 && r.Unlisted == 0:
		r.Status = NotNeeded
	case r.UntriagedCount() < max(count, len(failed)):
		r.Status = Triaged
	default:
		r.Status = Untriaged
	}
	if len(failed) > 0 || r.Unlisted > 0 {
		r.Note = note
	}
	return r
}

// WrongRate is the wrong tests over the tests judged (written less the untriaged); false when none were judged.
func WrongRate(wrong, written, untriaged int) (float64, bool) {
	judged := written - untriaged
	if judged <= 0 {
		return 0, false
	}
	return float64(int(float64(wrong)/float64(judged)*1000+0.5)) / 1000, true
}
