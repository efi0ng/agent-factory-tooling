package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Every value here is made up: the tool holds no project's values, a rules file does.
const testRules = `
issue_line = '^(Part of|Completes|Relates to) PRJ-[0-9]+$'
issue_key = '[A-Z]+-[0-9]+'
closing_words = ["Close", "Closes", "Closed", "Fix", "Fixes", "Fixed", "Resolve", "Resolves", "Resolved", "Complete", "Completes", "Completed"]
completes_words = ["Completes"]
plan_branch = '^wip/(prj-[0-9]+)-'
card_checked_paths = ["docs/map/", "notes/working/"]
audit_branch_prefix = "wip/audit-"
agent_author = '\[bot\]@users\.noreply\.github\.com$'
exempt_subject = '^Release (tools-)?v[0-9]+\.[0-9]+\.[0-9]+$'
`

const (
	agentEmail = "robot[bot]@users.noreply.github.com"
	ownerEmail = "owner@example.com"
)

// workspace is a planted repository with the rules file, on a branch, the author set by identity.
type workspace struct {
	t     *testing.T
	root  string
	rules string
}

func newWorkspace(t *testing.T, branch, email string) workspace {
	t.Helper()
	root, _ := plant(t)
	git(t, root, "checkout", "-q", "-b", branch)
	rules := filepath.Join(t.TempDir(), "commit-rules.toml")
	write(t, filepath.Dir(rules), filepath.Base(rules), testRules)
	t.Setenv("GIT_AUTHOR_NAME", "Robot") // CI has no identity of its own
	t.Setenv("GIT_COMMITTER_NAME", "Robot")
	t.Setenv("GIT_AUTHOR_EMAIL", email)
	t.Setenv("GIT_COMMITTER_EMAIL", email)
	return workspace{t, root, rules}
}

// file runs `message --file` on text with the given changes staged, and returns the exit code and output.
func (w workspace) file(text string, staged ...string) (int, string) {
	w.t.Helper()
	for _, name := range staged {
		write(w.t, w.root, name, "changed\n")
		git(w.t, w.root, "add", name)
	}
	msgFile := filepath.Join(w.t.TempDir(), "COMMIT_EDITMSG")
	write(w.t, filepath.Dir(msgFile), filepath.Base(msgFile), text)
	return w.run("--file", msgFile)
}

func (w workspace) run(args ...string) (int, string) {
	w.t.Helper()
	var out, errs bytes.Buffer
	code := run(append([]string{"message", "--rules", w.rules, "--root", w.root}, args...), &out, &errs)
	return code, out.String() + errs.String()
}

// commit makes a commit of the changes and returns its hash.
func (w workspace) commit(text string, changed ...string) string {
	w.t.Helper()
	for _, name := range changed {
		write(w.t, w.root, name, "changed "+text+"\n")
		git(w.t, w.root, "add", name)
	}
	git(w.t, w.root, "commit", "-q", "--allow-empty", "-m", text)
	return git(w.t, w.root, "rev-parse", "HEAD")
}

func refuses(t *testing.T, code int, out, rule, where string) {
	t.Helper()
	if code != 1 || !strings.Contains(out, "message: "+rule+": "+where+"\n  fix: ") {
		t.Fatalf("want exit 1 with %s: %s, got %d\n%s", rule, where, code, out)
	}
}

func passes(t *testing.T, code int, out string) {
	t.Helper()
	if code != 0 || out != "" {
		t.Fatalf("want exit 0 and no output, got %d\n%s", code, out)
	}
}

const goodTail = "\n\nPart of PRJ-7\n"

func TestRuleACardLineNamesExactlyOneExistingCard(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	write(t, w.root, "docs/map/two words.md", "")
	for _, line := range []string{"Card-checked: docs/map/nope.md", "Card-checked: docs/map/alpha.md docs/map/beta.md", "Card-checked:", "Card-checked: alpha.md", "Card-checked: docs/map/two words.md"} {
		code, out := w.file("Fix it"+"\n\n"+line+goodTail, "docs/map/alpha.md")
		refuses(t, code, out, ruleCardLine, line)
	}
	code, out := w.file("Fix it\n\nCard-checked: docs/map/alpha.md"+goodTail, "docs/map/alpha.md")
	passes(t, code, out)
}

func TestRuleBCardCheckedCommitChangesOnlyTheAllowedPaths(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	code, out := w.file("Check card\n\nCard-checked: docs/map/alpha.md"+goodTail, "docs/map/beta.md", "lib/work.py", "notes/working/log.md")
	refuses(t, code, out, ruleCardFiles, "lib/work.py")
	if strings.Contains(out, "notes/working") || strings.Contains(out, "docs/map/beta.md") {
		t.Fatalf("an allowed file was named: %s", out)
	}
	git(t, w.root, "reset", "-q", "lib/work.py")
	code, out = w.file("Check card\n\nCard-checked: docs/map/alpha.md" + goodTail)
	passes(t, code, out)
}

func TestRuleBReadsTheCommitsOwnDiffWhenPushing(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	base := git(t, w.root, "rev-parse", "HEAD")
	w.commit("Code and check\n\nCard-checked: docs/map/alpha.md"+goodTail, "docs/map/beta.md", "lib/work.py")
	w.commit("Later docs only"+goodTail, "docs/map/beta.md")
	code, out := w.run("--commits", base+"..HEAD", "--branch", "wip/prj-7-x")
	refuses(t, code, out, ruleCardFiles, "lib/work.py")
	if !strings.Contains(out, "message: commit ") || strings.Count(out, "message: commit ") != 1 {
		t.Fatalf("only the first commit has a refusal: %s", out)
	}
}

func TestRuleCLastLineIsTheIssueLineAsGitKeepsIt(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	for _, text := range []string{"Subject only\n", "Subject\n\nBody\n\nPart of PRJ-7 and more\n", "Subject\n\nPart of PRJ-7\n\nmore prose\n", "Subject\n\nCloses PRJ-7\n"} {
		code, out := w.file(text)
		if code != 1 || !strings.Contains(out, "message: issue-line: ") {
			t.Fatalf("%q: got %d\n%s", text, code, out)
		}
	}
	// comment lines, trailing blank lines, CRLF and a cherry-pick line are not the last line
	for _, text := range []string{
		"Subject\r\n\r\nPart of PRJ-7\r\n", "Subject\n\nPart of PRJ-7\n\n\n# Please enter the message\n# more\n",
		"Subject\n\nPart of PRJ-7\n\n(cherry picked from commit 0123abcd)\n",
		"Subject\n\nPart of PRJ-7\n# ------------------------ >8 ------------------------\nthe diff\n",
	} {
		code, out := w.file(text)
		passes(t, code, out)
	}
}

func TestRuleCDoesNotBindAnAuditBranchOrAToolsFixedForm(t *testing.T) {
	w := newWorkspace(t, "wip/audit-2026-12-09", agentEmail)
	code, out := w.file("Map audit: alpha\n\nCard-reviewed: docs/map/alpha.md\n")
	passes(t, code, out)
	w = newWorkspace(t, "wip/prj-7-x", agentEmail)
	code, out = w.file("Release v3.1.0\n\nShips: prj-7-x.\n")
	passes(t, code, out)
	code, out = w.file("Release the thing\n\nShips: prj-7-x.\n")
	refuses(t, code, out, ruleIssueLine, "Ships: prj-7-x.")
}

func TestRuleDNoClosingWordBeforeAKey(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	for _, line := range []string{"Closes PRJ-7", "fixes: PRJ-12", "Resolved PRJ-3", "Completes PRJ-7"} {
		code, out := w.file("Subject\n\n" + line + goodTail)
		refuses(t, code, out, ruleClosingWord, line)
	}
	for _, text := range []string{"Subject: close the loop and fix the bug\n" + goodTail, "Completes PRJ-8" + goodTail, "Completes PRJ-8\n\nCompletes PRJ-7 is not here, a step's key is" + goodTail} {
		code, out := w.file(text)
		if text[0] == 'C' && strings.Contains(text, "is not here") {
			refuses(t, code, out, ruleClosingWord, "Completes PRJ-7")
			continue
		}
		passes(t, code, out)
	}
}

func TestRuleDWithNoPlanKeyInTheBranchStillRefusesEveryClosingWordButCompletes(t *testing.T) {
	w := newWorkspace(t, "tidy-up", agentEmail)
	code, out := w.file("Subject\n\nCompletes PRJ-8" + goodTail)
	passes(t, code, out)
	for _, word := range []string{"Fixes", "Closes", "Resolves"} {
		code, out = w.file("Subject\n\n" + word + " PRJ-8" + goodTail)
		refuses(t, code, out, ruleClosingWord, word+" PRJ-8")
	}
	git(t, w.root, "checkout", "-q", "--detach")
	code, out = w.file("Subject\n\nCloses PRJ-8" + goodTail)
	refuses(t, code, out, ruleClosingWord, "Closes PRJ-8")
}

func TestRuleENoCoAuthoredByLine(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	code, out := w.file("Subject\n\nco-authored-by: Someone <s@example.com>" + goodTail)
	refuses(t, code, out, ruleCoAuthor, "co-authored-by: Someone <s@example.com>")
	code, out = w.file("Subject about Co-Authored-By in prose" + goodTail)
	passes(t, code, out)
}

func TestRuleFCardReviewedOnlyOnAnAuditBranch(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	code, out := w.file("Audit\n\nCard-reviewed: docs/map/alpha.md" + goodTail)
	refuses(t, code, out, ruleCardReviewed, "Card-reviewed: docs/map/alpha.md")
	git(t, w.root, "checkout", "-q", "-b", "wip/audit-2026-12-09")
	code, out = w.file("Audit\n\nCard-reviewed: docs/map/alpha.md\nCard-reviewed: docs/map/beta.md\n")
	passes(t, code, out)
}

func TestTheOwnersCommitIsHeldOnlyToTheCardLineRules(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", ownerEmail)
	code, out := w.file("Closes PRJ-7, no issue line\n\nCo-Authored-By: x <x@example.com>\n")
	passes(t, code, out)
	code, out = w.file("Subject\n\nCard-checked: docs/map/nope.md\nCard-reviewed: docs/map/alpha.md\n", "lib/work.py")
	refuses(t, code, out, ruleCardLine, "Card-checked: docs/map/nope.md")
	refuses(t, code, out, ruleCardFiles, "lib/work.py")
	refuses(t, code, out, ruleCardReviewed, "Card-reviewed: docs/map/alpha.md")
}

func TestAMergeIsHeldToRulesAAndFInAMainCheckoutAndALinkedWorktree(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	trunk := git(t, w.root, "branch", "--show-current")
	git(t, w.root, "checkout", "-q", "-b", "feature")
	w.commit("Feature work"+goodTail, "lib/work.py")
	git(t, w.root, "checkout", "-q", trunk)
	w.commit("Trunk work"+goodTail, "app/pages.py")
	linked := filepath.Join(t.TempDir(), "linked")
	git(t, w.root, "worktree", "add", "-q", "-b", "wip/prj-9-land", linked, trunk)
	for _, where := range []string{w.root, linked} {
		in := workspace{t, where, w.rules}
		git(t, where, "merge", "-q", "--no-ff", "--no-commit", "feature")
		// git's own wording and the Land form carry no issue line: fine for a merge
		code, out := in.file("Land prj-9-land (run 20261209-1)\n")
		passes(t, code, out)
		code, out = in.file("Land prj-9-land (run 20261209-1)\n\nCard-reviewed: docs/map/alpha.md\nCard-checked: docs/map/nope.md\n")
		refuses(t, code, out, ruleCardReviewed, "Card-reviewed: docs/map/alpha.md")
		refuses(t, code, out, ruleCardLine, "Card-checked: docs/map/nope.md")
		git(t, where, "merge", "--abort")
	}
	// with no merge under way the same message is an ordinary commit
	code, out := workspace{t, linked, w.rules}.file("Land prj-9-land (run 20261209-1)\n")
	refuses(t, code, out, ruleIssueLine, "Land prj-9-land (run 20261209-1)")
}

func TestTheCodeMadeFormsPassWhenPushed(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	base := git(t, w.root, "rev-parse", "HEAD")
	w.commit("Work" + goodTail)
	git(t, w.root, "checkout", "-q", "-b", "master-moved", base)
	w.commit("Master moved" + goodTail)
	git(t, w.root, "checkout", "-q", "wip/prj-7-x")
	git(t, w.root, "merge", "-q", "--no-ff", "-m", "Merge remote-tracking branch 'origin/master' into wip/prj-7-x", "master-moved")
	w.commit("Release v3.1.0\n\nShips: prj-7-x.\n")
	git(t, w.root, "checkout", "-q", "-b", "land/prj-7-x", base)
	git(t, w.root, "merge", "-q", "--no-ff", "-m", "Land prj-7-x (run 20261209-1)", "wip/prj-7-x")
	code, out := w.run("--commits", "HEAD", "--not", base, "--branch", "wip/prj-7-x")
	passes(t, code, out)

	git(t, w.root, "checkout", "-q", "-b", "wip/audit-2026-12-09", base)
	w.commit("Map audit: alpha, beta\n\nChecked.\n\nCard-reviewed: docs/map/alpha.md\nCard-reviewed: docs/map/beta.md\n")
	code, out = w.run("--commits", "HEAD", "--not", base, "--branch", "wip/audit-2026-12-09")
	passes(t, code, out)
}

func TestBothModesNeedExactlyOneOfFileAndCommitsAndATreeToRead(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	for _, args := range [][]string{{}, {"--file", "m", "--commits", "HEAD"}, {"--commits"}, {"--file"}, {"--bogus"}} {
		if code, out := w.run(args...); code != 2 {
			t.Fatalf("%v: got %d\n%s", args, code, out)
		}
	}
	var out, errs bytes.Buffer
	if code := run([]string{"message", "--file", "m"}, &out, &errs); code != 2 {
		t.Fatalf("no --rules: got %d", code)
	}
}

func TestAMissingOrBrokenRulesFileOrMapExitsTwoNeverZero(t *testing.T) {
	w := newWorkspace(t, "wip/prj-7-x", agentEmail)
	good := "Subject" + goodTail
	for name, text := range map[string]string{
		"missing key":   strings.Replace(testRules, "audit_branch_prefix", "other_key", 1),
		"unknown key":   testRules + "extra = 1\n",
		"bad regexp":    strings.Replace(testRules, "'^wip/(prj-[0-9]+)-'", "'^wip/(prj'", 1),
		"no plan group": strings.Replace(testRules, "'^wip/(prj-[0-9]+)-'", "'^wip/'", 1),
		"not toml":      "issue_line = \n",
		"no such file":  "",
	} {
		rules := filepath.Join(t.TempDir(), "r.toml")
		if name != "no such file" {
			write(t, filepath.Dir(rules), "r.toml", text)
		}
		w.rules = rules
		if code, out := w.file(good); code != 2 {
			t.Fatalf("%s: got %d\n%s", name, code, out)
		}
	}
	w = newWorkspace(t, "wip/prj-7-x", agentEmail)
	if err := os.RemoveAll(filepath.Join(w.root, "docs", "map")); err != nil {
		t.Fatal(err)
	}
	if code, out := w.file(good); code != 2 {
		t.Fatalf("no map: got %d\n%s", code, out)
	}
}

func TestTheRulesReadTheRawLineWhileTheToolsReadersStillSkipProse(t *testing.T) {
	text := "Subject\n\nCard-checked: the card was read against the change\nCard-checked: docs/map/alpha.md\n"
	if got := trailerValues(text, "Card-checked"); len(got) != 1 || got[0] != "docs/map/alpha.md" {
		t.Fatalf("trailerValues: %v", got)
	}
	if got := trailerLines(text, "Card-checked"); len(got) != 2 {
		t.Fatalf("trailerLines: %v", got)
	}
}
