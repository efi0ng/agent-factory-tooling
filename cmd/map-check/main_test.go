package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"strings"
	"testing"
)

func cardText(paths []string, verified string, body string) string {
	if body == "" {
		for _, name := range sections {
			body += "## " + name + "\nNone known.\n\n"
		}
	}
	listed := ""
	for _, path := range paths {
		listed += "  - " + path + "\n"
	}
	return "---\npaths:\n" + listed + "verified: " + verified + "\n---\n# Subject\n\n" + body
}

func write(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func git(t *testing.T, root string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@t"}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// plant makes a one-commit git repository holding a small code tree and two empty cards, and returns its
// root and commit.
func plant(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	write(t, root, "tools/alpha.py", "")
	write(t, root, "app/pages.py", "")
	write(t, root, "lib/work.py", "")
	write(t, root, "docs/map/README.md", "[alpha](alpha.md) [beta](beta.md)\n")
	write(t, root, "docs/map/alpha.md", "")
	write(t, root, "docs/map/beta.md", "")
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "x")
	return root, git(t, root, "rev-parse", "HEAD")
}

// soundMap is plant with both cards written: a map with no problems.
func soundMap(t *testing.T) (string, string) {
	root, head := plant(t)
	write(t, root, "docs/map/alpha.md", cardText([]string{"tools/alpha.py", "app"}, head, ""))
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py"}, head, ""))
	return root, head
}

func problems(t *testing.T, root string) []string {
	t.Helper()
	found, err := mapProblems(root)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestASoundMapHasNoProblems(t *testing.T) {
	root, _ := soundMap(t)
	if found := problems(t, root); len(found) != 0 {
		t.Fatalf("problems: %v", found)
	}
}

func TestACardMissingFromTheIndexAndADeadIndexLinkAreFound(t *testing.T) {
	root, head := soundMap(t)
	write(t, root, "docs/map/gamma.md", cardText([]string{"tools"}, head, ""))
	write(t, root, "docs/map/README.md", "[alpha](alpha.md) [beta](beta.md) [gone](gone.md)\n")
	want := []string{"the index links to gone.md, which does not exist", "gamma.md is not in the index (docs/map/README.md)"}
	if found := problems(t, root); !reflect.DeepEqual(found, want) {
		t.Fatalf("got %v", found)
	}
}

func TestAPathThatDoesNotExistIsFound(t *testing.T) {
	root, head := soundMap(t)
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py", "lib/gone.py"}, head, ""))
	want := []string{"beta.md: path lib/gone.py does not exist"}
	if found := problems(t, root); !reflect.DeepEqual(found, want) {
		t.Fatalf("got %v", found)
	}
}

func TestFrontMatterSectionsLinksPathsAndTheVerifiedCommitAreChecked(t *testing.T) {
	root, _ := soundMap(t)
	write(t, root, "docs/map/alpha.md", "# no front matter\n")
	body := ""
	for _, name := range sections {
		if name == "Gotchas" {
			name = "Tips"
		}
		body += "## " + name + "\nNone known.\n\n"
	}
	write(t, root, "docs/map/beta.md", cardText([]string{}, "deadbeef", body+"[x](nowhere.md) [web](https://x.y/z.md) [up](#top)\n"))
	found := problems(t, root)
	want := []string{
		"alpha.md has no front matter (paths, verified)",
		"beta.md has the sections ['What it is', 'Runs on', 'Used by', 'Touches', 'Tips', 'Removed'], " +
			"not ['What it is', 'Runs on', 'Used by', 'Touches', 'Gotchas', 'Removed']",
		"beta.md lists no paths",
		"beta.md: link nowhere.md does not exist",
		"beta.md: verified deadbeef is not a commit",
	}
	if !reflect.DeepEqual(found, want) {
		t.Fatalf("got %q", found)
	}
}

func TestAVerifiedCommitOffHeadsHistoryIsRefusedAndAnAncestorOrHeadPasses(t *testing.T) {
	root, first := soundMap(t)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "cards")
	head := git(t, root, "rev-parse", "HEAD")
	// A commit that exists but is on no branch: the old head, amended away.
	git(t, root, "commit", "-q", "--amend", "-m", "cards, amended")
	amendedAway := head
	write(t, root, "docs/map/alpha.md", cardText([]string{"tools/alpha.py", "app"}, first, ""))
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py"}, git(t, root, "rev-parse", "HEAD"), ""))
	if found := problems(t, root); len(found) != 0 {
		t.Fatalf("ancestor and HEAD itself: %v", found)
	}
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py"}, amendedAway, ""))
	want := []string{"beta.md: verified " + amendedAway + " is not on this branch (not an ancestor of HEAD)"}
	if found := problems(t, root); !reflect.DeepEqual(found, want) {
		t.Fatalf("got %q", found)
	}
}

func TestAMissingVerifiedLineIsFoundAndRemovedAndReadmeAreNotCards(t *testing.T) {
	root, head := soundMap(t)
	write(t, root, "docs/map/removed.md", "not a card\n")
	text := strings.Replace(cardText([]string{"lib/work.py"}, head, ""), "verified: "+head+"\n", "", 1)
	write(t, root, "docs/map/beta.md", text)
	want := []string{"beta.md: verified is missing"}
	if found := problems(t, root); !reflect.DeepEqual(found, want) {
		t.Fatalf("got %v", found)
	}
}

func TestAConflictMarkerInTheFrontMatterIsFound(t *testing.T) {
	root, head := soundMap(t)
	text := strings.Replace(cardText([]string{"lib/work.py"}, head, ""), "verified: "+head+"\n",
		"<<<<<<< HEAD\nverified: "+head+"\n=======\n>>>>>>>\n", 1)
	write(t, root, "docs/map/beta.md", text)
	want := []string{
		"beta.md: line 4 is a conflict marker (<<<<<<< HEAD)",
		"beta.md: line 6 is a conflict marker (=======)",
		"beta.md: line 7 is a conflict marker (>>>>>>>)",
	}
	if found := problems(t, root); !reflect.DeepEqual(found, want) {
		t.Fatalf("got %q", found)
	}
}

func TestAConflictMarkerInTheBodyIsFoundAndSoIsOneInACardWithoutFrontMatter(t *testing.T) {
	root, head := soundMap(t)
	body := ""
	for _, name := range sections {
		body += "## " + name + "\nNone known.\n\n"
	}
	body += "<<<<<<< ours\nnew\n||||||| base  \nold\n=======\nmine\n>>>>>>> branch\n"
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py"}, head, body))
	write(t, root, "docs/map/alpha.md", "<<<<<<< ours\n# no front matter\n")
	want := []string{
		"alpha.md: line 1 is a conflict marker (<<<<<<< ours)",
		"alpha.md has no front matter (paths, verified)",
		"beta.md: line 26 is a conflict marker (<<<<<<< ours)",
		"beta.md: line 28 is a conflict marker (||||||| base)",
		"beta.md: line 30 is a conflict marker (=======)",
		"beta.md: line 32 is a conflict marker (>>>>>>> branch)",
	}
	if found := problems(t, root); !reflect.DeepEqual(found, want) {
		t.Fatalf("got %q", found)
	}
}

func TestALoneSetextUnderlineOrAnOverlongRunIsNotAConflictMarker(t *testing.T) {
	root, head := soundMap(t)
	body := ""
	for _, name := range sections {
		body += "## " + name + "\nNone known.\n\n"
	}
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py"}, head, body+"Title\n=======\n<<<<<<<<\n>>>>>>>x\n"))
	if found := problems(t, root); len(found) != 0 {
		t.Fatalf("got %q", found)
	}
}

func TestTwoVerifiedLinesAreFound(t *testing.T) {
	root, head := soundMap(t)
	text := strings.Replace(cardText([]string{"lib/work.py"}, head, ""), "---\n# Subject", "verified: "+head+"\n---\n# Subject", 1)
	write(t, root, "docs/map/beta.md", text)
	want := []string{"beta.md: verified appears 2 times (one is allowed)"}
	if found := problems(t, root); !reflect.DeepEqual(found, want) {
		t.Fatalf("got %q", found)
	}
}

func TestCRLFCardsReadTheSameAsLF(t *testing.T) {
	root, head := soundMap(t)
	crlf := strings.ReplaceAll(cardText([]string{"lib/work.py"}, head, ""), "\n", "\r\n")
	write(t, root, "docs/map/beta.md", crlf)
	if found := problems(t, root); len(found) != 0 {
		t.Fatalf("problems: %v", found)
	}
}

func TestParseCardReadsPathsVerifiedSectionsAndLinks(t *testing.T) {
	card := parseCard("a.md", cardText([]string{"tools/x.py", "docs"}, "abc1234", "")+"[l](other.md#h) [w](http://x) [a](#a)\n")
	if !card.HasFrontMatter || card.Verified != "abc1234" || !reflect.DeepEqual(card.Paths, []string{"tools/x.py", "docs"}) ||
		!reflect.DeepEqual(card.Sections, sections) || !reflect.DeepEqual(card.Links(), []string{"other.md"}) {
		t.Fatalf("card: %+v links %v", card, card.Links())
	}
}

var (
	alpha = parseCard("alpha.md", cardText([]string{"tools/alpha.py", "app"}, "abc", ""))
	beta  = parseCard("beta.md", cardText([]string{"docs/guide.md", ".opencode/skills/x"}, "abc", ""))
)

func TestAChangeUnderACardsPathsNeedsTheCardChangedToo(t *testing.T) {
	for _, c := range []struct {
		changed []string
		want    []string
	}{
		{[]string{"tools/alpha.py"}, []string{"alpha.md"}},                                    // a file a card names
		{[]string{"app/deep/page.py"}, []string{"alpha.md"}},                                  // inside a folder a card names
		{[]string{"app_other/x.py", "tools/alpha.pyc"}, []string{}},                           // a longer name is not inside
		{[]string{"tools/alpha.py", "docs/map/alpha.md"}, []string{}},                         // the card changed too
		{[]string{"tools/alpha.py", "docs/map/beta.md"}, []string{"alpha.md"}},                // another card does not count
		{[]string{"docs/map/alpha.md", "docs/map/README.md"}, []string{}},                     // the map itself never asks
		{[]string{".opencode/skills/x/SKILL.md", ".skillshare/skills.lock.json"}, []string{}}, // synced copies never ask
		{[]string{"docs/guide.md", "app/x.py"}, []string{"alpha.md", "beta.md"}},
	} {
		if got := uncoupledCards(c.changed, []Card{alpha, beta}); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: got %v, want %v", c.changed, got, c.want)
		}
	}
}

// runMain runs the command line in process and returns the exit code and what it printed.
func runMain(args ...string) (int, string, string) {
	var out, errs bytes.Buffer
	code := run(args, &out, &errs)
	return code, out.String(), errs.String()
}

func TestCheckPrintsTheProblemsAndTheCountAndExitsOneWhenThereAreAny(t *testing.T) {
	root, head := soundMap(t)
	code, out, _ := runMain("check", "--root", root)
	if code != 0 || out != "map: 0 problem(s)\n" {
		t.Fatalf("sound: %d %q", code, out)
	}
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/gone.py"}, head, ""))
	code, out, _ = runMain("check", "--root", root)
	if code != 1 || out != "map: beta.md: path lib/gone.py does not exist\nmap: 1 problem(s)\n" {
		t.Fatalf("unsound: %d %q", code, out)
	}
}

func TestCouplingRefusesAnUncoupledBranchAndNamesTheCardsThenPasses(t *testing.T) {
	root, _ := soundMap(t)
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "cards")
	base := git(t, root, "rev-parse", "HEAD")
	write(t, root, "tools/alpha.py", "# changed\n")
	git(t, root, "commit", "-q", "-am", "code only")
	code, out, _ := runMain("coupling", "--root", root, "--base", base)
	if code != 1 || !strings.HasPrefix(out, "map: the branch changes files under the paths of docs/map/alpha.md without") ||
		!strings.Contains(out, "`verified:`") {
		t.Fatalf("uncoupled: %d %q", code, out)
	}
	write(t, root, "docs/map/alpha.md", strings.Replace(alphaText(t, root), "None known.", "Checked.", 1))
	git(t, root, "commit", "-q", "-am", "card")
	if code, out, _ = runMain("coupling", "--root", root, "--base", base); code != 0 || out != "" {
		t.Fatalf("coupled: %d %q", code, out)
	}
}

func alphaText(t *testing.T, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, "docs/map/alpha.md"))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestCardsJSONCarriesWhatACoverageCheckReads(t *testing.T) {
	root, head := soundMap(t)
	code, out, _ := runMain("cards", "--json", "--root", root)
	var cards []map[string]any
	if err := json.Unmarshal([]byte(out), &cards); err != nil || code != 0 {
		t.Fatalf("%d %v %q", code, err, out)
	}
	if len(cards) != 2 || cards[0]["name"] != "alpha.md" || cards[0]["verified"] != head ||
		!reflect.DeepEqual(cards[0]["paths"], []any{"tools/alpha.py", "app"}) ||
		!strings.Contains(cards[0]["text"].(string), "## Gotchas") {
		t.Fatalf("cards: %v", cards)
	}
}

func TestUsageErrorsExitTwo(t *testing.T) {
	for _, args := range [][]string{{}, {"bogus"}, {"coupling"}, {"cards"}, {"check", "--nope"}} {
		if code, _, _ := runMain(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if code, out, _ := runMain("--version"); code != 0 || !strings.HasPrefix(out, "map-check v"+Version+" (agent-factory-tooling ") ||
		!strings.HasSuffix(out, ")\n") {
		t.Errorf("version: %d %q", code, out)
	}
	if code, _, errs := runMain("check", "--root", t.TempDir()); code != 2 || !strings.Contains(errs, "map-check:") {
		t.Errorf("no map: %d %q", code, errs)
	}
}

func TestTheSuiteVersionIsTheBuildInfoMainVersionOrDevel(t *testing.T) {
	for _, c := range []struct {
		info *debug.BuildInfo
		ok   bool
		want string
	}{
		{&debug.BuildInfo{Main: debug.Module{Version: "v0.20261128.0"}}, true, "v0.20261128.0"},
		{&debug.BuildInfo{Main: debug.Module{Version: "(devel)"}}, true, "(devel)"},
		{&debug.BuildInfo{}, true, "(devel)"},
		{nil, false, "(devel)"},
	} {
		if got := suiteVersion(c.info, c.ok); got != c.want {
			t.Errorf("%+v: got %q, want %q", c.info, got, c.want)
		}
	}
}

func TestLookupNamesEveryMatchingCardOrWhyNone(t *testing.T) {
	root, _ := soundMap(t)
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py", "app/deep"}, "x", ""))
	write(t, root, "app_other/x.py", "")
	cards, err := loadCards(root)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"tools/alpha.py":          "alpha.md",          // a file a card names
		"app/pages.py":            "alpha.md",          // inside a folder a card names
		"app":                     "alpha.md, beta.md", // a folder: cards inside it count too, sorted
		"app/deep":                "alpha.md, beta.md", // both cover it
		"app_other":               "no card",           // not on the "/" boundary
		"app_other/x.py":          "no card",
		"lib":                     "beta.md",
		"docs/guide.md":           "no card",
		"docs/map":                "excluded (map file)",
		"docs/map/alpha.md":       "excluded (map file)",
		".opencode/skills/x":      "excluded (synced copy)",
		".skillshare/skills.lock": "excluded (synced copy)",
	} {
		if got := lookupAnswer(path, cards); got != want {
			t.Errorf("%s: got %q, want %q", path, got, want)
		}
		// Lookup and coupling agree on what never asks for a card.
		if excluded := strings.HasPrefix(want, "excluded"); excluded != (exclusion(path+"/") != "") {
			t.Errorf("%s: lookup and coupling disagree", path)
		}
		if strings.HasPrefix(want, "excluded") && len(uncoupledCards([]string{path + "/x"}, cards)) != 0 {
			t.Errorf("%s: coupling asks for a card", path)
		}
	}
}

func TestLookupCommandLineFormatNormalisingAndErrors(t *testing.T) {
	root, _ := soundMap(t)
	abs, err := filepath.Abs(root)
	if err != nil {
		t.Fatal(err)
	}
	code, out, _ := runMain("lookup", "--root", root, `tools\alpha.py`, "./lib/work.py", filepath.Join(abs, "app", "pages.py"), "docs/guide.md", "app/")
	want := "tools/alpha.py: alpha.md\nlib/work.py: beta.md\napp/pages.py: alpha.md\ndocs/guide.md: no card\napp: alpha.md\n"
	if code != 0 || out != want {
		t.Fatalf("got %d %q, want %q", code, out, want)
	}
	if strings.Contains(out, "None known") || strings.Contains(out, "paths:") {
		t.Errorf("card text printed: %q", out)
	}
	outside := filepath.Join(filepath.Dir(abs), "elsewhere.py")
	for _, args := range [][]string{{"lookup", "--root", root}, {"lookup", "--root", root, "../x.py"}, {"lookup", "--root", root, outside}} {
		if code, _, errs := runMain(args...); code != 2 || !strings.Contains(errs, "map-check:") {
			t.Errorf("%v: exit %d %q, want 2", args, code, errs)
		}
	}
}

func TestLookupReadsTheCardsAsTheyAreOnDiskNow(t *testing.T) {
	root, _ := soundMap(t)
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py", "tools/alpha.py"}, "x", ""))
	if code, out, _ := runMain("lookup", "--root", root, "tools/alpha.py"); code != 0 || out != "tools/alpha.py: alpha.md, beta.md\n" {
		t.Fatalf("got %d %q", code, out)
	}
}
