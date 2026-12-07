// Package result is what a review run says: the JSON the caller reads and the record's layout. It is built from plain
// facts (no pod, git or broker), so the rules that turn a run into a result are tested alone.
package result

import (
	"fmt"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/review/findings"
	"github.com/efi0ng/agent-factory-tooling/internal/review/harness"
	"github.com/efi0ng/agent-factory-tooling/internal/review/pytest"
	"github.com/efi0ng/agent-factory-tooling/internal/review/testrun"
	"github.com/efi0ng/agent-factory-tooling/internal/review/triage"
)

// Names of the files in a record (besides tests/ and the prompts).
const (
	ResultFile   = "result.json"
	FindingsFile = "findings.json"
	VerdictsFile = "verdicts.json"
	HarnessOut   = "harness.out"
	InstallOut   = "harness-install.out"
	TriageOut    = "triage.out"
	ReportFile   = "harness.txt"
	SpendFile    = "model-spend.json"
	SessionOut   = "session.out" // `review session`: the pass's output
	AfterOut     = "after.out"   // `review session`: the after command's output
)

// Cost is the lease's cost in dollars as the pool reported it at release (the idle time after it is charged later),
// and the model's by the harness's own estimate.
type Cost struct {
	PodUSD   float64 `json:"pod_usd"`
	IdleUSD  float64 `json:"idle_usd"`
	TotalUSD float64 `json:"lease_total_usd"`
	// IdleBoundUSD is the most the pod's idle after the release can cost; ChargedUSD is own + idle so far + that bound,
	// the number to count for the lease.
	IdleBoundUSD float64 `json:"idle_bound_usd"`
	ChargedUSD   float64 `json:"charged_usd"`
	ModelUSD     float64 `json:"model_usd"`
}

// PodCap says the job was stopped at the pod cap.
type PodCap struct {
	CapUSD  float64 `json:"cap_usd"`
	Stopped bool    `json:"stopped"`
}

// Counts are the findings by kind.
type Counts struct {
	EvidenceShown int `json:"evidence_shown"`
	EvidenceGaps  int `json:"evidence_gaps"`
	Correctness   int `json:"correctness"`
	Confirmed     int `json:"confirmed"`
	Unconfirmed   int `json:"unconfirmed"`
	PushBack      int `json:"push_back"`
}

// Tests are the catching tests and how the failures were judged.
type Tests struct {
	Written   int      `json:"written"`
	Passed    int      `json:"passed"`
	Failed    int      `json:"failed"`
	CodeBugs  int      `json:"code_bugs"`
	Wrong     int      `json:"wrong"`
	Untriaged int      `json:"untriaged"`
	WrongRate *float64 `json:"wrong_rate"` // wrong over written less untriaged; null when none were judged
}

// Result is the whole result.
type Result struct {
	Plan           string                 `json:"plan"`
	Branch         string                 `json:"branch"`
	Head           string                 `json:"head"`
	RunID          string                 `json:"run_id"`
	Model          string                 `json:"model"`
	Trial          bool                   `json:"trial"`
	Ran            bool                   `json:"ran"`
	NotRun         string                 `json:"not_run,omitempty"`
	Record         string                 `json:"record"`
	ReleaseError   string                 `json:"release_error,omitempty"`
	Published      bool                   `json:"published"`
	PublishNote    string                 `json:"publish_note,omitempty"`
	HarnessVersion string                 `json:"harness_version,omitempty"`
	Counts         Counts                 `json:"counts"`
	RecordNote     string                 `json:"record_note,omitempty"`
	FindingsNote   string                 `json:"findings_note,omitempty"`
	Confirmed      []findings.Confirmed   `json:"confirmed"`
	Unconfirmed    []findings.Unconfirmed `json:"unconfirmed"`
	Tests          Tests                  `json:"tests"`
	Triage         triage.Result          `json:"triage"`
	FailedTests    []string               `json:"failed_tests"`
	FailureOutput  string                 `json:"failure_output,omitempty"`
	Cost           Cost                   `json:"cost"`
	ModelSpend     harness.State          `json:"model_spend"`
	PodCap         PodCap                 `json:"pod_cap"`
	Session        *Session               `json:"session,omitempty"` // set by `review session`; the review fields above are then empty
}

// AfterOutputLimit is how much of the after command's output (its tail) the result keeps; the record has all of it.
const AfterOutputLimit = 20000

// Session is what `review session` adds: the pass and the after command. NotRun says which limit stopped a pass.
type Session struct {
	PassExit    int    `json:"pass_exit"`
	AfterRan    bool   `json:"after_ran"`
	AfterExit   int    `json:"after_exit"`
	AfterOutput string `json:"after_output"`
	AfterNote   string `json:"after_note,omitempty"`
}

// SessionFacts is what a session found out.
type SessionFacts struct {
	PassRC      int
	AfterRan    bool
	AfterRC     int
	AfterOut    string
	AfterLimitS int // the after command's limit, for the note of a timeout
}

// Facts is what a run found out. Strings are the record's files' text; NotRun is why the job stopped early, if it did.
type Facts struct {
	Plan, Branch, Head, RunID, Model, Record string
	Trial                                    bool
	NotRun                                   string
	HarnessOut, Report, Findings             string
	Tests                                    []testrun.Output // each test entry's output, in the order of the entries
	Verdicts                                 string
	TriageNote                               string // why the verdicts are not used, when they are not
	HarnessRC                                int
	TestsTimedOut                            bool
	TestLimitS                               int
	Spend                                    harness.State
	Lease                                    Cost
	PodCapUSD                                float64
	PodCapStopped                            bool
	ReleaseError                             string
	RecordNote                               string
	Session                                  *SessionFacts // set by `review session`
}

// Of is the result of a run.
func Of(f Facts) Result {
	r := Result{ReleaseError: f.ReleaseError, RecordNote: f.RecordNote, Plan: f.Plan, Branch: f.Branch, Head: f.Head, RunID: f.RunID, Model: f.Model, Trial: f.Trial, Record: f.Record,
		Cost: f.Lease, ModelSpend: f.Spend, PodCap: PodCap{f.PodCapUSD, f.PodCapStopped}, HarnessVersion: firstLine(f.Report),
		Confirmed: []findings.Confirmed{}, Unconfirmed: []findings.Unconfirmed{}, FailedTests: []string{},
		Triage: triage.Of(nil, "", "", 0)}
	r.Cost.ModelUSD = f.Spend.Spent
	if f.Session != nil {
		return sessionOf(r, f)
	}
	reports := testrun.ReadAll(f.Tests)
	passed, failed, failing := testrun.Totals(reports)
	file, err := findings.Parse(f.Findings)
	switch {
	case err != nil:
		r.FindingsNote = "findings.json is not valid JSON"
	case strings.TrimSpace(f.Findings) == "":
		r.FindingsNote = "the harness wrote no findings.json"
	}
	switch {
	case f.NotRun != "":
		r.NotRun = f.NotRun
	case f.TestsTimedOut:
		r.NotRun = fmt.Sprintf("the tests did not finish within %d s", f.TestLimitS)
	case passed+failed == 0 && f.Spend.Cut != "" && f.Spend.Cut == "writer" && len(file.Correctness) == 0:
		r.NotRun = fmt.Sprintf("the model spend cap ($%.2f) was reached before any test was written", f.Spend.Cap)
	case passed+failed == 0 && f.HarnessRC != 0 && f.Spend.Cut == "" && len(file.Correctness)+len(file.Evidence)+len(file.PushBack) == 0:
		r.NotRun = fmt.Sprintf("the harness failed (exit %d): %s", f.HarnessRC, harness.FailureLine(f.HarnessOut))
	}
	if r.NotRun != "" {
		return r
	}
	r.Ran = true
	if failed > 0 {
		r.FailureOutput = testrun.FailureOutput(reports, pytest.FailureOutputLimit)
	}
	r.FailedTests = failing
	r.Triage = triage.Of(failing, f.Verdicts, f.TriageNote, failed)
	if r.Triage.Note == "" && r.Triage.UntriagedCount() > 0 && f.Spend.Cut == "triage" {
		r.Triage.Note = fmt.Sprintf("the triage pass was stopped at the model spend cap ($%.2f)", f.Spend.Cap)
	}
	rate, ok := triage.WrongRate(len(r.Triage.Wrong), passed+failed, r.Triage.UntriagedCount())
	r.Tests = Tests{Written: passed + failed, Passed: passed, Failed: failed, CodeBugs: len(r.Triage.CodeBugs),
		Wrong: len(r.Triage.Wrong), Untriaged: r.Triage.UntriagedCount()}
	if ok {
		r.Tests.WrongRate = &rate
	}
	r.Confirmed, r.Unconfirmed = findings.Judge(file.Correctness, failing, r.Triage)
	if r.Confirmed == nil {
		r.Confirmed = []findings.Confirmed{}
	}
	if r.Unconfirmed == nil {
		r.Unconfirmed = []findings.Unconfirmed{}
	}
	r.Counts = Counts{Correctness: len(file.Correctness), Confirmed: len(r.Confirmed), Unconfirmed: len(r.Unconfirmed), PushBack: len(file.PushBack)}
	for _, e := range file.Evidence {
		if e.Shown {
			r.Counts.EvidenceShown++
		} else {
			r.Counts.EvidenceGaps++
		}
	}
	return r
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(line)
}

// Summary is a run in one line.
func (r Result) Summary() string {
	if r.Session != nil {
		if !r.Ran {
			return "review: session not run: " + r.NotRun
		}
		return fmt.Sprintf("review: session ran; after exit %d; pod $%.2f, model $%.2f", r.Session.AfterExit, r.Cost.PodUSD, r.Cost.ModelUSD)
	}
	if !r.Ran {
		return "review: not run: " + r.NotRun
	}
	c, t := r.Counts, r.Tests
	return fmt.Sprintf("review: %d correctness (%d confirmed, %d unconfirmed), %d evidence gaps, %d push-back; %d tests written, %d passed, %d code bugs, %d wrong, %d untriaged; pod $%.2f, model $%.2f",
		c.Correctness, c.Confirmed, c.Unconfirmed, c.EvidenceGaps, c.PushBack, t.Written, t.Passed, t.CodeBugs, t.Wrong, t.Untriaged, r.Cost.PodUSD, r.Cost.ModelUSD)
}

// sessionOf is a session's result: it ran when its after command did, whatever that command's exit status; a pass that
// was stopped (a cap, a limit, a failure) has the reason in NotRun and no after command.
func sessionOf(r Result, f Facts) Result {
	sf := f.Session
	r.Session = &Session{PassExit: sf.PassRC, AfterRan: sf.AfterRan, AfterExit: sf.AfterRC, AfterOutput: tail(sf.AfterOut, AfterOutputLimit)}
	switch {
	case f.NotRun != "":
		r.NotRun = f.NotRun
	case !sf.AfterRan:
		r.NotRun = "the after command did not run"
	default:
		r.Ran = true
		if sf.AfterRC == 124 {
			r.Session.AfterNote = fmt.Sprintf("the after command ran past %d s", sf.AfterLimitS)
		}
	}
	return r
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return "[earlier output is in the record's " + AfterOut + "]\n" + s[len(s)-n:]
}
