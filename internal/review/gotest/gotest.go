// Package gotest reads a test run's output as `go test -json` prints it: the counts, the failed tests' ids and the
// failures' text. Lines that are not JSON events (the go command's own messages) are ignored.
package gotest

import (
	"encoding/json"
	"strconv"
	"strings"
)

type event struct {
	Action      string
	Package     string
	ImportPath  string // of a build-output event: the package under build
	FailedBuild string // of a package's fail event: the build that failed, when it did
	Test        string
	Output      string
}

// Run is what one `go test -json` run said.
type Run struct {
	Passed, Failed int
	// Failing is the failed tests' ids, `<package>::<Test>` (a subtest is `Test/sub`), in the order they finished; a
	// package that failed with no failed test of its own (a build error, a panic outside a test) is its import path.
	Failing []string
	output  map[string]string // id -> what the failure printed
}

// Read counts the tests of the leaves of the test tree: a test with subtests counts only when it fails by itself (no
// subtest failed), so a failed subtest is one failure. Skipped tests are not counted. rc is the command's exit status:
// a failing exit with no failed test in the output (the toolchain missing, the output not JSON) is one failure, so
// nothing reads as green.
func Read(out string, rc int) Run {
	status := map[string]string{} // package\x00test -> pass|fail|skip
	var order []string
	output := map[string]string{}
	buildOut := map[string]string{} // the compiler's messages, by the build they belong to
	pkgFailed := map[string]bool{}
	var pkgOrder []string
	for _, line := range strings.Split(out, "\n") {
		var e event
		if !strings.HasPrefix(strings.TrimSpace(line), "{") || json.Unmarshal([]byte(line), &e) != nil {
			continue
		}
		if e.Action == "build-output" {
			buildOut[e.ImportPath] += e.Output
		}
		if e.Package == "" {
			continue
		}
		id := e.Package + "::" + e.Test
		if e.Test == "" {
			id = e.Package
		}
		switch e.Action {
		case "output":
			output[id] += e.Output
		case "pass", "fail", "skip":
			if e.Test == "" {
				if e.Action == "fail" && !pkgFailed[e.Package] {
					output[id] = buildOut[e.FailedBuild] + output[id]
					pkgFailed[e.Package] = true
					pkgOrder = append(pkgOrder, e.Package)
				}
				continue
			}
			if _, seen := status[id]; !seen {
				order = append(order, id)
			}
			status[id] = e.Action
		}
	}
	parent := map[string]bool{}      // has subtests
	failedChild := map[string]bool{} // has a failed subtest
	for _, id := range order {
		for i := len(id) - 1; i > strings.Index(id, "::")+2; i-- {
			if id[i] != '/' {
				continue
			}
			parent[id[:i]] = true
			if status[id] == "fail" {
				failedChild[id[:i]] = true
			}
		}
	}
	r := Run{output: map[string]string{}}
	failedIn := map[string]bool{}
	for _, id := range order {
		switch {
		case status[id] == "skip":
		case status[id] == "pass" && !parent[id]:
			r.Passed++
		case status[id] == "fail" && !failedChild[id]:
			r.Failed++
			r.Failing = append(r.Failing, id)
			r.output[id] = output[id]
			failedIn[id[:strings.Index(id, "::")]] = true
		}
	}
	for _, p := range pkgOrder {
		if !failedIn[p] {
			r.Failed++
			r.Failing = append(r.Failing, p)
			r.output[p] = output[p]
		}
	}
	if rc != 0 && r.Failed == 0 {
		id := "go test (exit " + strconv.Itoa(rc) + ")"
		r.Failed, r.Failing, r.output[id] = 1, []string{id}, out
	}
	return r
}

// FailureOutput is what the failed tests printed, each under its id, cut to limit bytes.
func (r Run) FailureOutput(limit int) string {
	var b strings.Builder
	for _, id := range r.Failing {
		b.WriteString("=== " + id + " ===\n" + strings.TrimRight(r.output[id], "\n") + "\n")
	}
	s := b.String()
	if len(s) > limit {
		return strings.TrimRight(s[:limit], " \n") + "\n... (cut; the whole output is in the record)"
	}
	return s
}
