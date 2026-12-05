// Package testrun reads the output of a test entry in the format its entry names, so the rest of the review sees one
// shape for pytest and Go: the counts, the failed tests' ids and the failures' text.
package testrun

import (
	"fmt"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/gotest"
	"github.com/efi0ng/agent-factory-tooling/internal/review/pytest"
)

// Output is what an entry's command printed and how it exited.
type Output struct {
	Entry config.Test
	Text  string
	RC    int
}

// Report is an output read.
type Report struct {
	Entry          config.Test
	Passed, Failed int
	Failing        []string
	text           string
	goRun          gotest.Run
}

// Read is the output as its entry's format reads it.
func Read(o Output) Report {
	r := Report{Entry: o.Entry, text: o.Text}
	if o.Entry.Format == config.FormatGoTest {
		r.goRun = gotest.Read(o.Text, o.RC)
		r.Passed, r.Failed, r.Failing = r.goRun.Passed, r.goRun.Failed, r.goRun.Failing
		return r
	}
	r.Passed, r.Failed = pytest.Counts(o.Text)
	r.Failing = pytest.Failed(o.Text)
	return r
}

// FailureOutput is the failures' text of this output, cut to limit bytes.
func (r Report) FailureOutput(limit int) string {
	if r.Entry.Format == config.FormatGoTest {
		return r.goRun.FailureOutput(limit)
	}
	return pytest.FailureOutput(r.text, limit)
}

// ReadAll reads every entry's output.
func ReadAll(outs []Output) []Report {
	reports := make([]Report, len(outs))
	for i, o := range outs {
		reports[i] = Read(o)
	}
	return reports
}

// Totals is the counts of all entries, and the ids of the failed tests of those with a failed count (when a run's
// failed count is zero, ids in its output are not read as failures).
func Totals(reports []Report) (passed, failed int, failing []string) {
	failing = []string{}
	for _, r := range reports {
		passed += r.Passed
		failed += r.Failed
		if r.Failed > 0 {
			failing = append(failing, r.Failing...)
		}
	}
	return
}

// Named is every id any entry's output names as failed, counts aside; what the triage is started from.
func Named(reports []Report) []string {
	var ids []string
	for _, r := range reports {
		ids = append(ids, r.Failing...)
	}
	return ids
}

// FailureOutput is the failures' text of every entry that has failures: with one entry just its text, with several each
// under the entry's folder; each entry's text is cut to limit bytes.
func FailureOutput(reports []Report, limit int) string {
	if len(reports) == 1 {
		return reports[0].FailureOutput(limit)
	}
	var parts []string
	for _, r := range reports {
		if r.Failed > 0 || len(r.Failing) > 0 {
			parts = append(parts, fmt.Sprintf("### %s (%s)\n\n%s", r.Entry.Dir, r.Entry.Format, r.FailureOutput(limit)))
		}
	}
	return strings.Join(parts, "\n")
}

// OutFile is the name of the file the entry's output is kept in: the format's name, numbered from the second entry of
// a format.
func OutFile(entries []config.Test, i int) string {
	n := 0
	for _, e := range entries[:i] {
		if e.Format == entries[i].Format {
			n++
		}
	}
	if n == 0 {
		return entries[i].Format + ".out"
	}
	return fmt.Sprintf("%s-%d.out", entries[i].Format, n+1)
}
