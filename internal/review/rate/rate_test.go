package rate_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/rate"
	"github.com/efi0ng/agent-factory-tooling/internal/review/result"
)

// Claim 8: per plan, the findings by kind, confirmed code bugs, wrong tests and the wrong-test rate; trials, runs that did
// not run and untriaged tests stay out of the denominator.
func TestRateTotalsEachPlanAndLeavesTrialsAndUntriagedOut(t *testing.T) {
	dir := t.TempDir()
	put := func(id string, r result.Result) {
		data, _ := json.Marshal(r)
		if err := os.MkdirAll(filepath.Join(dir, id), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, id, result.ResultFile), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	counts := func(shown, gaps, found, confirmed, pushBack int) result.Counts {
		return result.Counts{EvidenceShown: shown, EvidenceGaps: gaps, Correctness: found, Confirmed: confirmed, PushBack: pushBack}
	}
	put("r1", result.Result{Plan: "alpha", Ran: true, Counts: counts(3, 1, 4, 1, 2), Tests: result.Tests{Written: 10, Wrong: 2, Untriaged: 2}})
	put("r2", result.Result{Plan: "alpha", Ran: true, Counts: counts(1, 0, 1, 1, 0), Tests: result.Tests{Written: 6, Wrong: 0}})
	put("r3", result.Result{Plan: "alpha", Ran: true, Trial: true, Counts: counts(9, 9, 9, 9, 9), Tests: result.Tests{Written: 99, Wrong: 99}})
	put("r4", result.Result{Plan: "alpha", Ran: false})
	put("r5", result.Result{Plan: "beta", Ran: true, Counts: counts(0, 2, 0, 0, 1), Tests: result.Tests{Written: 4, Wrong: 1, Untriaged: 4}})
	if err := os.MkdirAll(filepath.Join(dir, "r6"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "r6", result.ResultFile), []byte("{broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	plans, err := rate.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	rate.Print(&out, plans)
	want := []string{
		"alpha: 2 runs; correctness 5 found, 2 confirmed code bugs; evidence 5 claims, 1 gaps; push-back 2; tests 16 written, 2 wrong, 2 untriaged; wrong rate 14%; 2 left out",
		"beta: 1 runs; correctness 0 found, 0 confirmed code bugs; evidence 2 claims, 2 gaps; push-back 1; tests 4 written, 1 wrong, 4 untriaged; wrong rate -; 0 left out",
		"overall: 3 runs;",
	}
	for _, line := range want {
		if !strings.Contains(out.String(), line) {
			t.Errorf("missing %q in\n%s", line, out.String())
		}
	}
}
