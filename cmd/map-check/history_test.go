package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

// commitOn commits everything (an empty commit when nothing changed) with the committer date 2026-<month>-01.
func commitOn(t *testing.T, root, month, message string) {
	t.Helper()
	date := "2026-" + month + "-01T12:00:00+00:00"
	cmd := exec.Command("git", "-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "add", "-A")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("add: %v\n%s", err, out)
	}
	cmd = exec.Command("git", "-C", root, "-c", "user.name=t", "-c", "user.email=t@t", "commit", "-q", "--allow-empty", "-m", message)
	cmd.Env = append(os.Environ(), "GIT_COMMITTER_DATE="+date, "GIT_AUTHOR_DATE="+date)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("commit: %v\n%s", err, out)
	}
}

// queueRepo has three cards added in three months; the names do not sort in that order.
func queueRepo(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	git(t, root, "init", "-q")
	for i, name := range []string{"zeta", "mid", "alpha"} {
		write(t, root, "docs/map/"+name+".md", "v1\n")
		commitOn(t, root, "0"+string(rune('1'+i)), "add "+name)
	}
	return root
}

func queueNames(t *testing.T, root string) []string {
	t.Helper()
	queue, err := auditQueue(root)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range queue {
		names = append(names, strings.TrimSuffix(entry.Name, ".md"))
	}
	return names
}

func TestCouplingPassesOnACardCheckedLineOfTheBranchAndRefusesWithoutOne(t *testing.T) {
	root, _ := soundMap(t)
	git(t, root, "add", "-A")
	// On the base already: this line must not count for the branch that follows.
	git(t, root, "commit", "-q", "-m", "cards\n\nCard-checked: docs/map/alpha.md")
	base := git(t, root, "rev-parse", "HEAD")
	write(t, root, "tools/alpha.py", "# changed\n")
	git(t, root, "commit", "-q", "-am", "code only")
	if code, out, _ := runMain("coupling", "--root", root, "--base", base); code != 1 || !strings.Contains(out, "docs/map/alpha.md") {
		t.Fatalf("line on the base counted: %d %q", code, out)
	}
	// A line for a card the branch does not reach changes nothing; one for the touched card passes.
	git(t, root, "commit", "-q", "--allow-empty", "-m", "beta\n\nCard-checked: docs/map/beta.md")
	if code, _, _ := runMain("coupling", "--root", root, "--base", base); code != 1 {
		t.Fatalf("untouched card's line counted: %d", code)
	}
	git(t, root, "commit", "-q", "--allow-empty", "-m", "alpha\n\nCard-checked: docs/map/alpha.md")
	if code, out, _ := runMain("coupling", "--root", root, "--base", base); code != 0 || out != "" {
		t.Fatalf("checked: %d %q", code, out)
	}
}

func TestACardCheckedLineNamingNoCardIsAnError(t *testing.T) {
	root, _ := soundMap(t)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "cards")
	base := git(t, root, "rev-parse", "HEAD")
	git(t, root, "commit", "-q", "--allow-empty", "-m", "x\n\nCard-checked: docs/map/nope.md\nCard-checked: docs/map/README.md\nCard-checked: alpha.md")
	code, out, _ := runMain("coupling", "--root", root, "--base", base)
	if code != 1 || strings.Count(out, "names no card") != 3 {
		t.Fatalf("got %d %q", code, out)
	}
}

func TestAnEditOrACardCheckedLineNeverMovesACardInTheQueue(t *testing.T) {
	root := queueRepo(t)
	want := []string{"zeta", "mid", "alpha"}
	if got := queueNames(t, root); !reflect.DeepEqual(got, want) {
		t.Fatalf("added order: %v", got)
	}
	write(t, root, "docs/map/zeta.md", "v2\n")
	commitOn(t, root, "09", "edit zeta\n\nCard-checked: docs/map/zeta.md")
	if got := queueNames(t, root); !reflect.DeepEqual(got, want) {
		t.Fatalf("after an edit and a check: %v", got)
	}
}

func TestACardNamedInANewerReviewMovesToTheBackAndAGoneCardIsIgnored(t *testing.T) {
	root := queueRepo(t)
	commitOn(t, root, "10", "audit\n\nCard-reviewed: docs/map/mid.md\nCard-reviewed: docs/map/gone.md\nCard-reviewed: docs/map/alpha.md was read")
	if got, want := queueNames(t, root), []string{"zeta", "alpha", "mid"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("one reviewed: %v", got)
	}
	commitOn(t, root, "11", "audit\n\nCard-reviewed: docs/map/zeta.md")
	write(t, root, "docs/map/mid.md", "v2\n")
	commitOn(t, root, "12", "edit after its review")
	if got, want := queueNames(t, root), []string{"alpha", "mid", "zeta"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("two reviewed, one edited since: %v", got)
	}
}

func TestQueueCommandListsTheFirstCardsAsTextOrJSONAndCardsJSONCarriesTheReview(t *testing.T) {
	root := queueRepo(t)
	commitOn(t, root, "10", "audit\n\nCard-reviewed: docs/map/zeta.md")
	reviewed := git(t, root, "rev-parse", "HEAD")
	code, out, _ := runMain("queue", "--root", root, "--count", "2")
	if code != 0 || out != "mid.md\tnever reviewed\nalpha.md\tnever reviewed\n" {
		t.Fatalf("text: %d %q", code, out)
	}
	var queue []map[string]any
	code, out, _ = runMain("queue", "--root", root, "--json")
	if err := json.Unmarshal([]byte(out), &queue); err != nil || code != 0 || len(queue) != 3 || queue[0]["reviewed"] != nil {
		t.Fatalf("json: %d %v %q", code, err, out)
	}
	if review, _ := queue[2]["reviewed"].(map[string]any); review["commit"] != reviewed || !strings.HasPrefix(review["date"].(string), "2026-10-01") {
		t.Fatalf("last: %v", queue[2])
	}
	var cards []map[string]any
	_, out, _ = runMain("cards", "--json", "--root", root)
	if err := json.Unmarshal([]byte(out), &cards); err != nil || cards[2]["name"] != "zeta.md" || cards[2]["reviewed"] == nil {
		t.Fatalf("cards: %v %q", err, out)
	}
}

func TestACardCheckedLineOfSeveralWordsIsProseAndCoversNothing(t *testing.T) {
	root, _ := soundMap(t)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "cards")
	base := git(t, root, "rev-parse", "HEAD")
	write(t, root, "tools/alpha.py", "# changed\n")
	git(t, root, "commit", "-q", "-am", "code\n\nthe branch names it in a\nCard-checked: commit line.\nCard-checked: docs/map/alpha.md is fine")
	code, out, _ := runMain("coupling", "--root", root, "--base", base)
	if code != 1 || strings.Contains(out, "names no card") || !strings.Contains(out, "docs/map/alpha.md") {
		t.Fatalf("prose line: %d %q", code, out)
	}
}
