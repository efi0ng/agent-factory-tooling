// Package rate summarises the review records of a folder: per plan, the findings by kind, the confirmed code bugs, the
// wrong tests and the wrong-test rate. Trials, sessions, runs that did not run and untriaged tests stay out of the rate.
package rate

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"

	"github.com/efi0ng/agent-factory-tooling/internal/review/result"
)

// Plan is one plan's totals over its counted runs.
type Plan struct {
	Name                      string
	Runs                      int
	Evidence, Gaps            int
	Correctness, Confirmed    int
	PushBack                  int
	Written, Wrong, Untriaged int
	Skipped                   int // runs left out: trials, not run, unreadable
}

// Rate is wrong over the tests judged; false when none were.
func (p Plan) Rate() (float64, bool) {
	if judged := p.Written - p.Untriaged; judged > 0 {
		return float64(p.Wrong) / float64(judged), true
	}
	return 0, false
}

// Read totals the records `<dir>/<run>/result.json` by plan, in plan order.
func Read(dir string) ([]Plan, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*", result.ResultFile))
	if err != nil {
		return nil, err
	}
	by := map[string]*Plan{}
	for _, file := range files {
		var r result.Result
		data, err := os.ReadFile(file)
		if err == nil {
			err = json.Unmarshal(data, &r)
		}
		name := r.Plan
		if err != nil {
			name = "(unreadable)"
		}
		p := by[name]
		if p == nil {
			p = &Plan{Name: name}
			by[name] = p
		}
		if err != nil || r.Trial || !r.Ran || r.Session != nil { // a session is not a review
			p.Skipped++
			continue
		}
		p.Runs++
		p.Evidence += r.Counts.EvidenceShown + r.Counts.EvidenceGaps
		p.Gaps += r.Counts.EvidenceGaps
		p.Correctness += r.Counts.Correctness
		p.Confirmed += r.Counts.Confirmed
		p.PushBack += r.Counts.PushBack
		p.Written += r.Tests.Written
		p.Wrong += r.Tests.Wrong
		p.Untriaged += r.Tests.Untriaged
	}
	plans := make([]Plan, 0, len(by))
	for _, p := range by {
		plans = append(plans, *p)
	}
	sort.Slice(plans, func(i, j int) bool { return plans[i].Name < plans[j].Name })
	return plans, nil
}

// Print writes one line per plan and an overall line.
func Print(w io.Writer, plans []Plan) {
	var all Plan
	for _, p := range plans {
		fmt.Fprintln(w, line(p.Name, p))
		all.Runs += p.Runs
		all.Evidence += p.Evidence
		all.Gaps += p.Gaps
		all.Correctness += p.Correctness
		all.Confirmed += p.Confirmed
		all.PushBack += p.PushBack
		all.Written += p.Written
		all.Wrong += p.Wrong
		all.Untriaged += p.Untriaged
		all.Skipped += p.Skipped
	}
	if len(plans) == 0 {
		fmt.Fprintln(w, "no review records")
		return
	}
	fmt.Fprintln(w, line("overall", all))
}

func line(name string, p Plan) string {
	rate := "-"
	if r, ok := p.Rate(); ok {
		rate = fmt.Sprintf("%.0f%%", r*100)
	}
	return fmt.Sprintf("%s: %d runs; correctness %d found, %d confirmed code bugs; evidence %d claims, %d gaps; push-back %d; tests %d written, %d wrong, %d untriaged; wrong rate %s; %d left out",
		name, p.Runs, p.Correctness, p.Confirmed, p.Evidence, p.Gaps, p.PushBack, p.Written, p.Wrong, p.Untriaged, rate, p.Skipped)
}
