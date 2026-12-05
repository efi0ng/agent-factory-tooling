package run_test

import (
	"context"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
	"github.com/efi0ng/agent-factory-tooling/internal/review/run"
)

// A recorded `go test -json` run of one package with one failing test and one passing.
const goFailing = `{"Action":"start","Package":"example.com/m/catch"}
{"Action":"run","Package":"example.com/m/catch","Test":"TestLosesTheLastRow"}
{"Action":"output","Package":"example.com/m/catch","Test":"TestLosesTheLastRow","Output":"    rows_test.go:12: want 3 rows, got 2\n"}
{"Action":"fail","Package":"example.com/m/catch","Test":"TestLosesTheLastRow","Elapsed":0}
{"Action":"run","Package":"example.com/m/catch","Test":"TestKeepsTheFirst"}
{"Action":"pass","Package":"example.com/m/catch","Test":"TestKeepsTheFirst","Elapsed":0}
{"Action":"fail","Package":"example.com/m/catch","Elapsed":0.01}
`

func twoEntries(r *rig) {
	r.job.Config.CatchDir, r.job.Config.Commands.Test = "", ""
	r.job.Config.Tests = []config.Test{
		{Dir: "test/catch", Command: "TEST-CMD pytest", Format: config.FormatPytest},
		{Dir: "go/catch", Command: "TEST-CMD cd go && go test -json ./catch/...", Format: config.FormatGoTest},
	}
}

func uploaded(r *rig, name string) string {
	return r.pod.uploads["/work/review/"+r.pool.requests[0].Run+"/out/"+name]
}

// Claim: with a pytest and a gotest entry the writer is told both folders, each command runs on its own folder, both
// entries' failures reach the result and the triage input with the same verdict schema, and a Go failure judged a code bug
// confirms a finding.
func TestAPytestAndAGotestEntryBothReachTheWriterTheResultAndTheTriage(t *testing.T) {
	r := newRig(t)
	twoEntries(r)
	call := 0
	r.pod.on["tests"] = func(_ context.Context, out io.Writer) (int, error) {
		call++
		if call == 1 {
			_, _ = io.WriteString(out, failingTest)
		} else {
			_, _ = io.WriteString(out, goFailing)
		}
		return 1, nil
	}
	r.pod.record["findings.json"] = []byte(`{"correctness":[{"id":"c1","title":"last row","test":"example.com/m/catch::TestLosesTheLastRow","evidence":"e"}]}`)
	r.pod.record["verdicts.json"] = []byte(`[{"test":"example.com/m/catch::TestLosesTheLastRow","verdict":"code_bug","evidence":"rows.go:9 drops it"},{"test":"t::one","verdict":"wrong_test","reason":"never claimed"}]`)
	code, res := r.run()
	if code != run.ExitRan {
		t.Fatalf("exit %d: %s", code, r.output())
	}
	if call != 2 {
		t.Fatalf("the test commands ran %d times, want 2", call)
	}
	if want := []string{"t::one", "example.com/m/catch::TestLosesTheLastRow"}; !slices.Equal(res.FailedTests, want) {
		t.Fatalf("failed tests %v, want %v", res.FailedTests, want)
	}
	if res.Tests.Written != 3 || res.Tests.Passed != 1 || res.Tests.Failed != 2 || res.Tests.CodeBugs != 1 || res.Tests.Wrong != 1 || len(res.Confirmed) != 1 {
		t.Fatalf("tests %+v, confirmed %+v", res.Tests, res.Confirmed)
	}
	for _, want := range []string{"want 3 rows, got 2", "### go/catch (gotest)", "### test/catch (pytest)"} {
		if !strings.Contains(res.FailureOutput, want) {
			t.Errorf("the result's failure output lacks %q:\n%s", want, res.FailureOutput)
		}
	}
	writer := uploaded(r, "writer-input.md")
	for _, want := range []string{"test/catch: pytest tests", "go/catch: Go tests", "::<TestName>"} {
		if !strings.Contains(writer, want) {
			t.Errorf("the writer's input lacks %q:\n%s", want, writer)
		}
	}
	triage := uploaded(r, "triage-input.md")
	for _, want := range []string{"t::one", "example.com/m/catch::TestLosesTheLastRow", "want 3 rows, got 2", "code_bug|wrong_test|undecided"} {
		if !strings.Contains(triage, want) {
			t.Errorf("the triage input lacks %q:\n%s", want, triage)
		}
	}
	all := strings.ReplaceAll(strings.Join(r.pod.cmds, "\n"), `'\''`, "'") // undo the quoting of the command inside bash -c
	for _, want := range []string{"mkdir -p 'test/catch' 'go/catch'", "export REVIEW_CATCH_DIR='go/catch'", "export REVIEW_CATCH_DIR='test/catch'", "gotest.out", "pytest.out"} {
		if !strings.Contains(all, want) {
			t.Errorf("no command has %q", want)
		}
	}
}

// Claim: one pytest entry, written the old way, is told its one folder in the old words and has the old triage input.
func TestOnePytestEntryIsToldItsFolderInTheOldWords(t *testing.T) {
	r := newRig(t)
	r.pod.on["tests"] = exits(1, failingTest)
	if code, _ := r.run(); code != run.ExitRan {
		t.Fatalf("exit %d: %s", code, r.output())
	}
	if want := "Write each correctness finding's catching test under test/catch in the clone; its \"test\" is that test's id as the test runner names it.\n"; !strings.HasSuffix(uploaded(r, "writer-input.md"), want) {
		t.Errorf("the writer's footer changed:\n%s", uploaded(r, "writer-input.md"))
	}
	if triage := uploaded(r, "triage-input.md"); strings.Contains(triage, "###") || !strings.Contains(triage, "FAILED t::one") {
		t.Errorf("the triage input changed:\n%s", triage)
	}
}
