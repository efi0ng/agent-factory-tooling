package main

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func gitT(t *testing.T, root, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// importCommit adds one commit on ref (after from, when given) holding files (name -> content) on top of its parent's
// files, through `git fast-import`: one process, where building the history with `git commit` is slow on Windows.
func importCommit(t *testing.T, root, ref, from string, files map[string]string) {
	t.Helper()
	var stream strings.Builder
	fmt.Fprintf(&stream, "commit %s\ncommitter t <t@example.com> 0 +0000\ndata 1\nc\n", ref)
	if from != "" {
		fmt.Fprintf(&stream, "from %s\n", from)
	}
	for name, text := range files {
		fmt.Fprintf(&stream, "M 644 inline %s\ndata %d\n%s\n", name, len(text), text)
	}
	gitT(t, root, stream.String(), "fast-import", "--quiet")
}

// history is a repository with `base`, a branch that changes files (`tested`) and then `head`. Counted: ci/pod_*.sh
// and tools/. The records ref holds what `records` makes from the tested commit.
type history struct{ root string }

func newHistory(t *testing.T, tested, head map[string]string, records func(tested string) map[string]string) history {
	t.Helper()
	root := t.TempDir()
	gitT(t, root, "", "init", "-q", "-b", "main")
	importCommit(t, root, "refs/heads/base", "", map[string]string{"ci/pod_a.sh": "v1", "ci/other.sh": "v1", "tools/x.txt": "v1"})
	importCommit(t, root, "refs/heads/main", "refs/heads/base", tested)
	testedID := gitT(t, root, "", "rev-parse", "main")
	tip := "main"
	if head != nil {
		tip = "head"
		importCommit(t, root, "refs/heads/head", testedID, head)
	}
	if records != nil {
		importCommit(t, root, "refs/records", "", records(testedID))
	}
	gitT(t, root, "", "checkout", "-q", tip)
	return history{root: root}
}

func (h history) run() (int, string, string) {
	var out, errs bytes.Buffer
	code := run([]string{"--root", h.root, "--base", "base", "--path", "ci/pod_*.sh", "--path", "tools/",
		"--records", "refs/records", "--glob", "runs/*/r*/result.json",
		"--where", "branch=wip/plan", "--where", "outcome=green", "--commit-key", "branch_head"}, &out, &errs)
	return code, out.String(), errs.String()
}

func result(branch, outcome, head string) map[string]string {
	return map[string]string{"runs/a/r01/result.json": `{"run_id":"run-1","branch":"` + branch + `","outcome":"` + outcome + `","branch_head":"` + head + `"}`}
}

var (
	podChange = map[string]string{"ci/pod_a.sh": "v2"}
	docsOnly  = map[string]string{"docs.txt": "after the soak"}
)

func TestNothingCountedChangedPasses(t *testing.T) {
	h := newHistory(t, docsOnly, nil, nil)
	code, out, _ := h.run()
	if code != 0 || !strings.Contains(out, "no counted file changed") {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestChangedWithoutRecordIsRefusedAndNamesFiles(t *testing.T) {
	h := newHistory(t, podChange, nil, func(string) map[string]string { return map[string]string{"runs/a/r01/other.txt": "x"} })
	code, out, _ := h.run()
	if code != 1 || !strings.Contains(out, "ci/pod_a.sh") || !strings.Contains(out, "no record covers") {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestGreenRecordAtOlderCommitWithSameCountedFilesCovers(t *testing.T) {
	h := newHistory(t, podChange, docsOnly, func(tested string) map[string]string { return result("wip/plan", "green", tested) })
	code, out, _ := h.run()
	if code != 0 || !strings.Contains(out, "runs/a/r01/result.json (run run-1)") {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestRecordWithDifferentCountedFilesIsRefused(t *testing.T) {
	h := newHistory(t, podChange, map[string]string{"tools/x.txt": "v2"},
		func(tested string) map[string]string { return result("wip/plan", "green", tested) })
	if code, out, _ := h.run(); code != 1 {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestRecordOfAnotherBranchIsRefused(t *testing.T) {
	h := newHistory(t, podChange, nil, func(tested string) map[string]string { return result("wip/other", "green", tested) })
	if code, out, _ := h.run(); code != 1 {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestRedRecordIsRefused(t *testing.T) {
	h := newHistory(t, podChange, nil, func(tested string) map[string]string { return result("wip/plan", "red", tested) })
	if code, out, _ := h.run(); code != 1 {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestRecordWithoutCommitKeyDoesNotCount(t *testing.T) {
	h := newHistory(t, podChange, nil, func(string) map[string]string {
		return map[string]string{"runs/a/r01/result.json": `{"run_id":"old","branch":"wip/plan","outcome":"green"}`}
	})
	if code, out, _ := h.run(); code != 1 {
		t.Fatalf("code %d, output %q", code, out)
	}
}

func TestMissingRecordsRefIsAUsageErrorSaidInWords(t *testing.T) {
	h := newHistory(t, podChange, nil, nil)
	code, _, errs := h.run()
	if code != 2 || !strings.Contains(errs, `the records ref "refs/records" does not exist here`) {
		t.Fatalf("code %d, stderr %q", code, errs)
	}
}
