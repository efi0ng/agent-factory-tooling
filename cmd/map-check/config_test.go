package main

import (
	"reflect"
	"strings"
	"testing"
)

var (
	quality   = append(append([]string{}, sections...), "Quality")
	avoid     = []string{"What it is", "Runs on", "Used by", "Touches", "Gotchas", "Avoid", "Removed"}
	avoidBoth = append(append([]string{}, avoid...), "Quality")
)

// mapOf is a sound map whose two cards carry the given sections, each holding a line of text, and map.toml with
// the given text (nil: no file).
func mapOf(t *testing.T, config *string, names []string, last string) string {
	t.Helper()
	root, head := soundMap(t)
	body := ""
	for i, name := range names {
		text := "None known.\n"
		if i == len(names)-1 && last != "" {
			text = last
		}
		body += "## " + name + "\n" + text + "\n"
	}
	write(t, root, "docs/map/alpha.md", cardText([]string{"tools/alpha.py", "app"}, head, body))
	write(t, root, "docs/map/beta.md", cardText([]string{"lib/work.py"}, head, body))
	if config != nil {
		write(t, root, "docs/map/map.toml", *config)
	}
	return root
}

func str(s string) *string { return &s }

func wrongSections(card string, have, want []string) string {
	return card + " has the sections " + pyList(have) + ", not " + pyList(want)
}

func TestNoConfigOrAnOffConfigRejectsAnOptionalSection(t *testing.T) {
	for name, config := range map[string]*string{
		"no file": nil, "empty file": str(""), "empty list": str("sections = []\n"), "comments only": str("# off\r\n\r\n"),
	} {
		for card, have := range map[string][]string{"Quality": quality, "Avoid": avoid} {
			root := mapOf(t, config, have, "")
			want := []string{wrongSections("alpha.md", have, sections), wrongSections("beta.md", have, sections)}
			if found := problems(t, root); !reflect.DeepEqual(found, want) {
				t.Errorf("%s, %s: got %q", name, card, found)
			}
		}
	}
}

func TestAvoidSitsAfterGotchasBeforeRemovedWhateverTheListOrder(t *testing.T) {
	both := str(`sections = ["quality", "avoid"]`)
	if found := problems(t, mapOf(t, both, avoidBoth, "")); len(found) != 0 {
		t.Errorf("both on: %q", found)
	}
	alone := str(`sections = ["avoid"]`)
	if found := problems(t, mapOf(t, alone, avoid, "")); len(found) != 0 {
		t.Errorf("avoid alone: %q", found)
	}
	last := append(append([]string{}, sections...), "Avoid")
	misplaced := problems(t, mapOf(t, alone, last, ""))
	if want := wrongSections("alpha.md", last, avoid); len(misplaced) != 2 || misplaced[0] != want {
		t.Errorf("avoid alone, Avoid after Removed: %q", misplaced)
	}
}

func TestStandingDecisionsIsOptionalAtItsOldSlotOnly(t *testing.T) {
	slot := []string{"What it is", "Runs on", "Used by", "Touches", "Standing decisions", "Gotchas", "Removed"}
	for name, have := range map[string][]string{"without": sections, "at its slot": slot} {
		if found := problems(t, mapOf(t, nil, have, "")); len(found) != 0 {
			t.Errorf("%s: %q", name, found)
		}
	}
	late := []string{"What it is", "Runs on", "Used by", "Touches", "Gotchas", "Standing decisions", "Removed"}
	if found := problems(t, mapOf(t, nil, late, "")); len(found) != 2 || found[0] != wrongSections("alpha.md", late, slot) {
		t.Errorf("after Gotchas: %q", found)
	}
}

func TestQualitySwitchedOnIsExpectedLastAfterRemoved(t *testing.T) {
	on := str("# optional sections\r\n\r\nsections = [\"quality\"]\r\n")
	if found := problems(t, mapOf(t, on, quality, "")); len(found) != 0 {
		t.Errorf("on, with Quality: %q", found)
	}
	missing := problems(t, mapOf(t, on, sections, ""))
	if want := wrongSections("alpha.md", sections, quality); len(missing) != 2 || missing[0] != want {
		t.Errorf("on, without Quality: %q", missing)
	}
	early := []string{"What it is", "Runs on", "Used by", "Touches", "Gotchas", "Quality", "Removed"}
	misplaced := problems(t, mapOf(t, on, early, ""))
	if want := wrongSections("alpha.md", early, quality); len(misplaced) != 2 || misplaced[0] != want {
		t.Errorf("on, Quality before Removed: %q", misplaced)
	}
}

func TestABadConfigIsAProblemAndAMisspeltNameIsNotReadAsOff(t *testing.T) {
	for config, want := range map[string]string{
		`sections = ["qualty"]`:               `map.toml: unknown section "qualty"`,
		`sections = ["quality", "quality"]`:   `map.toml: section "quality" appears twice`,
		`other = 1`:                           `map.toml: unknown key "other"`,
		`sections = ['quality']`:              `map.toml: line 1 is not sections = [...]`,
		`sections = ["quality",]`:             `map.toml: line 1 is not sections = [...]`,
		`[tool]`:                              `map.toml: line 1 is not sections = [...]`,
		"# c\n\nsections = [\"quality\"] # x": `map.toml: line 3 is not sections = [...]`,
		"sections = []\nsections = []":        `map.toml: line 2 is not sections = [...]`,
	} {
		root := t.TempDir()
		write(t, root, "docs/map/map.toml", config+"\n")
		if _, found, err := loadConfig(root); err != nil || !reflect.DeepEqual(found, []string{want}) {
			t.Errorf("%q: got %q (%v), want %q", config, found, err, want)
		}
	}
}

func TestEmptySectionsAreFoundInAnyPositionAndCommentsAndBlanksCountAsEmpty(t *testing.T) {
	for name, tc := range map[string]struct {
		body string
		want []string
	}{
		"last, nothing":      {"## A\ntext\n\n## B\n", []string{"B"}},
		"first and middle":   {"## A\n## B\ntext\n## C\n\n\n## D\ntext", []string{"A", "C"}},
		"comment":            {"## A\n<!-- none -->\n## B\ntext", []string{"A"}},
		"multi-line comment": {"## A\n<!--\nnone\n-->\n\n## B\ntext", []string{"A"}},
		"comment and text":   {"## A\n<!-- why -->\ntext\n", []string{}},
		"sub-heading":        {"## A\n### Sub\n", []string{}},
	} {
		if got := emptySections(tc.body); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestAnEmptyLastSectionIsAProblemWhateverTheSwitch(t *testing.T) {
	off := problems(t, mapOf(t, nil, sections, "<!-- none -->\n"))
	on := problems(t, mapOf(t, str(`sections = ["quality"]`), quality, "\n"))
	if !reflect.DeepEqual(off, []string{"alpha.md: section Removed is empty", "beta.md: section Removed is empty"}) ||
		!reflect.DeepEqual(on, []string{"alpha.md: section Quality is empty", "beta.md: section Quality is empty"}) {
		t.Errorf("off %q, on %q", off, on)
	}
}

func TestACheckReportsABadConfigButCardsAndCouplingIgnoreIt(t *testing.T) {
	root := mapOf(t, str("nonsense\n"), sections, "")
	code, out, _ := runMain("check", "--root", root)
	if want := "map: map.toml: line 1 is not sections = [...]\nmap: 1 problem(s)\n"; code != 1 || out != want {
		t.Errorf("check: %d %q", code, out)
	}
	if code, out, _ := runMain("cards", "--json", "--root", root); code != 0 || !strings.Contains(out, `"sections":["What it is"`) {
		t.Errorf("cards: %d %q", code, out)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "cards")
	if code, out, _ := runMain("coupling", "--root", root, "--base", "HEAD"); code != 0 || out != "" {
		t.Errorf("coupling: %d %q", code, out)
	}
}
