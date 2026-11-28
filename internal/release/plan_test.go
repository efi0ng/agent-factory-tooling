package main

import (
	"strings"
	"testing"
)

func TestRaiseFollowsSemver(t *testing.T) {
	for _, c := range []struct {
		from string
		bump Bump
		want string
	}{
		{"0.0.0", Major, "1.0.0"}, {"0.0.0", Minor, "0.1.0"}, {"0.0.0", Patch, "0.0.1"},
		{"1.4.2", Major, "2.0.0"}, {"1.4.2", Minor, "1.5.0"}, {"1.4.2", Patch, "1.4.3"}, {"1.9.9", Patch, "1.9.10"},
	} {
		if got, err := raise(c.from, c.bump); err != nil || got != c.want {
			t.Errorf("raise(%s, %d) = %q, %v; want %s", c.from, c.bump, got, err, c.want)
		}
	}
	if _, err := raise("v1.0", Patch); err == nil {
		t.Error("a version that is not MAJOR.MINOR.PATCH was raised")
	}
}

func TestNextTagCountsFromZeroWithinTheDayOnly(t *testing.T) {
	for _, c := range []struct {
		tags []string
		want string
	}{
		{nil, "v0.20261128.0"},
		{[]string{"v0.20261127.4"}, "v0.20261128.0"},
		{[]string{"v0.20261128.0"}, "v0.20261128.1"},
		{[]string{"v0.20261128.1", "v0.20261128.10", "v0.20261128.2"}, "v0.20261128.11"},
		{[]string{"v0.20261128.x", "v0.202611280.5"}, "v0.20261128.0"},
	} {
		if got, err := nextTag("20261128", c.tags); err != nil || got != c.want {
			t.Errorf("nextTag(%q) = %q, %v; want %s", c.tags, got, err, c.want)
		}
	}
	if _, err := nextTag("2026-11-28", nil); err == nil {
		t.Error("a date that is not YYYYMMDD was taken")
	}
}

func TestANewSectionGoesAboveTheNewestAndAReleasedVersionIsRefused(t *testing.T) {
	old := "# alpha changelog\n\n## 1.0.0\n\nFirst.\n"
	got, err := withSection("alpha", old, "1.1.0", "Second.")
	if want := "# alpha changelog\n\n## 1.1.0\n\nSecond.\n\n## 1.0.0\n\nFirst.\n"; err != nil || got != want {
		t.Errorf("got %q, %v; want %q", got, err, want)
	}
	if got, _ := withSection("alpha", "# alpha changelog\n", "1.0.0", "First."); got != "# alpha changelog\n\n## 1.0.0\n\nFirst.\n" {
		t.Errorf("first section: %q", got)
	}
	if got, _ := withSection("alpha", "", "1.0.0", "First."); got != "# alpha changelog\n\n## 1.0.0\n\nFirst.\n" {
		t.Errorf("no changelog yet: %q", got)
	}
	if _, err := withSection("alpha", old, "1.0.0", "Again."); err == nil || !strings.Contains(err.Error(), "never made twice") {
		t.Errorf("a released version was written again: %v", err)
	}
}

func TestPlanRaisesByTheLargestBumpJoinsTheNotesAndLeavesOtherToolsAlone(t *testing.T) {
	tools := map[string]Tool{"alpha": {"1.2.3", "# alpha changelog\n"}, "beta": {"0.1.0", ""}}
	changes := map[string][]Change{"alpha": {{"b.md", "PATCH\r\nFixed a thing.\r\n"}, {"a.md", "MINOR\n\nAdded a flag.\n"}}}
	release, err := Plan(tools, changes, "20261128", []string{"v0.20261128.0"})
	if err != nil {
		t.Fatal(err)
	}
	alpha := release.Tools["alpha"]
	if release.Tag != "v0.20261128.1" || alpha.Version != "1.3.0" || len(release.Tools) != 1 {
		t.Fatalf("got %+v", release)
	}
	if alpha.Notes != "Added a flag.\n\nFixed a thing." || !strings.Contains(alpha.Changelog, "## 1.3.0\n\nAdded a flag.") {
		t.Errorf("notes in file-name order: %q / %q", alpha.Notes, alpha.Changelog)
	}
	if got := release.CommitMessage(); got != "Release v0.20261128.1\n\nalpha 1.3.0\n" {
		t.Errorf("commit message %q", got)
	}
	if got := release.TagMessage(); got != "agent-factory-tooling v0.20261128.1\n\n## alpha 1.3.0\n\nAdded a flag.\n\nFixed a thing.\n" {
		t.Errorf("tag message %q", got)
	}
}

func TestPlanWithNoChangeFilesWaitingReleasesNothing(t *testing.T) {
	tools := map[string]Tool{"alpha": {"1.0.0", "# alpha changelog\n"}}
	for _, changes := range []map[string][]Change{nil, {}} {
		release, err := Plan(tools, changes, "20261128", nil)
		if release != nil || err == nil || !strings.Contains(err.Error(), "nothing to release") {
			t.Errorf("%v: got %+v, %v", changes, release, err)
		}
	}
}

func TestPlanRefuses(t *testing.T) {
	tools := map[string]Tool{"alpha": {"1.0.0", "# alpha changelog\n\n## 2.0.0\n\nx\n"}}
	for name, c := range map[string]struct {
		changes map[string][]Change
		want    string
	}{
		"nothing to release":   {map[string][]Change{}, "nothing to release"},
		"an unknown tool":      {map[string][]Change{"gamma": {{"a.md", "PATCH\nx"}}}, "there is no tool cmd/gamma"},
		"a bad first line":     {map[string][]Change{"alpha": {{"a.md", "minor-ish\nx"}}}, "changes/alpha/a.md: the first line"},
		"no notes":             {map[string][]Change{"alpha": {{"a.md", "PATCH\n\n"}}}, "no notes"},
		"a version in the log": {map[string][]Change{"alpha": {{"a.md", "MAJOR\nx"}}}, "already in its CHANGELOG.md"},
	} {
		if _, err := Plan(tools, c.changes, "20261128", nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}

func TestTheVersionConstantIsReadAndRewrittenInPlace(t *testing.T) {
	source := "package main\n\n// Version is this tool's own version.\nconst Version = \"0.0.0\"\n"
	if got, err := readVersion(source); err != nil || got != "0.0.0" {
		t.Errorf("read %q, %v", got, err)
	}
	if got := writeVersion(source, "1.0.0"); got != strings.Replace(source, "0.0.0", "1.0.0", 1) {
		t.Errorf("wrote %q", got)
	}
	if _, err := readVersion("package main\n"); err == nil {
		t.Error("a version.go without the constant was read")
	}
}

func TestAssetNames(t *testing.T) {
	got := []string{}
	for _, platform := range platforms {
		got = append(got, assetName("map-check", platform))
	}
	if strings.Join(got, " ") != "map-check-windows-amd64.exe map-check-linux-amd64 map-check-darwin-arm64" {
		t.Errorf("got %q", got)
	}
}
