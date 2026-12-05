package gotest_test

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/review/gotest"
)

// testdata/failing.json is `go test -count=1 -json ./...` as Go 1.27 printed it for two packages: one with a pass, a
// failure, a skip and a test whose subtest failed (one passed), the other with a compile error.

// Claim: a gotest entry's failures come from the events with their package, test name and output; a failed subtest is one
// failure (not also its parent), a skip is not counted, a build error fails its package with the compiler's message.
func TestFailuresComeFromTheEventsWithPackageTestAndOutput(t *testing.T) {
	data, err := os.ReadFile("testdata/failing.json")
	if err != nil {
		t.Fatal(err)
	}
	// the go command's own lines are mixed in with the events, as 2>&1 does
	out := "go: downloading example.com/x v1.0.0\n" + string(data)
	r := gotest.Read(out, 1)
	want := []string{"example.com/rec/catch::TestFails", "example.com/rec/catch::TestGroup/bad", "example.com/rec/broken"}
	if got := append([]string(nil), r.Failing...); len(got) != 3 || !sameSet(got, want) {
		t.Fatalf("failing = %v, want %v", r.Failing, want)
	}
	if r.Passed != 2 || r.Failed != 3 { // TestPasses and TestGroup/ok; the skip and the parent are not counted
		t.Fatalf("passed %d failed %d, want 2 and 3", r.Passed, r.Failed)
	}
	text := r.FailureOutput(20000)
	for _, need := range []string{"want 3, got 4", "subtest broke", "undefined: undefinedThing", "=== example.com/rec/catch::TestFails ==="} {
		if !strings.Contains(text, need) {
			t.Errorf("the failure output lacks %q:\n%s", need, text)
		}
	}
	if strings.Contains(text, "TestPasses") {
		t.Errorf("a passing test's output is in the failure output:\n%s", text)
	}
}

// Claim: nothing reads as green when the command failed without any test result (no toolchain, no JSON), and a clean run
// counts no failure.
func TestACommandThatFailedWithoutAnyTestResultIsAFailure(t *testing.T) {
	r := gotest.Read("bash: go: command not found\n", 127)
	if r.Failed != 1 || !reflect.DeepEqual(r.Failing, []string{"go test (exit 127)"}) || !strings.Contains(r.FailureOutput(1000), "command not found") {
		t.Fatalf("%+v", r)
	}
	clean := gotest.Read(`{"Action":"start","Package":"p"}`+"\n"+`{"Action":"output","Package":"p","Output":"?   \tp\t[no test files]\n"}`+"\n"+`{"Action":"skip","Package":"p"}`+"\n", 0)
	if clean.Failed != 0 || clean.Passed != 0 || len(clean.Failing) != 0 {
		t.Fatalf("%+v", clean)
	}
}

func sameSet(a, b []string) bool {
	seen := map[string]int{}
	for _, s := range a {
		seen[s]++
	}
	for _, s := range b {
		seen[s]--
	}
	for _, n := range seen {
		if n != 0 {
			return false
		}
	}
	return true
}
