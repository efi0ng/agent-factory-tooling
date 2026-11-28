package main

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Bump is how far a change file raises its tool's version.
type Bump int

const (
	Patch Bump = iota + 1
	Minor
	Major
)

var bumps = map[string]Bump{"PATCH": Patch, "MINOR": Minor, "MAJOR": Major}

// Tool is a tool as it stands before the release.
type Tool struct {
	Version   string // its version.go: the last released version, "0.0.0" before the first
	Changelog string // its CHANGELOG.md
}

// Change is one change file, changes/<tool>/<Name>.
type Change struct {
	Name    string
	Content string
}

// Raised is a tool the release raises.
type Raised struct {
	Version   string // the new version
	Changelog string // CHANGELOG.md with the new section
	Notes     string // the change files' notes, joined
}

// Release is what a release writes.
type Release struct {
	Tag   string
	Tools map[string]Raised
}

// parseChange reads a change file: the first line is the bump, the rest the notes.
func parseChange(tool string, c Change) (Bump, string, error) {
	text := strings.ReplaceAll(c.Content, "\r\n", "\n")
	first, rest, _ := strings.Cut(text, "\n")
	bump, ok := bumps[strings.TrimSpace(first)]
	if !ok {
		return 0, "", fmt.Errorf("changes/%s/%s: the first line must be MAJOR, MINOR or PATCH, not %q", tool, c.Name, first)
	}
	notes := strings.TrimSpace(rest)
	if notes == "" {
		return 0, "", fmt.Errorf("changes/%s/%s: no notes after the first line", tool, c.Name)
	}
	return bump, notes, nil
}

var semver = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)$`)

// raise is version raised by bump, by the semver rules.
func raise(version string, bump Bump) (string, error) {
	m := semver.FindStringSubmatch(version)
	if m == nil {
		return "", fmt.Errorf("version %q is not MAJOR.MINOR.PATCH", version)
	}
	n := [3]int{}
	for i := range n {
		n[i], _ = strconv.Atoi(m[i+1])
	}
	switch bump {
	case Major:
		n = [3]int{n[0] + 1, 0, 0}
	case Minor:
		n = [3]int{n[0], n[1] + 1, 0}
	case Patch:
		n[2]++
	}
	return fmt.Sprintf("%d.%d.%d", n[0], n[1], n[2]), nil
}

// withSection is changelog with a "## version" section holding notes, above the newest one.
func withSection(tool, changelog, version, notes string) (string, error) {
	changelog = strings.ReplaceAll(changelog, "\r\n", "\n")
	if changelog == "" {
		changelog = "# " + tool + " changelog\n"
	}
	heading := "## " + version
	for _, line := range strings.Split(changelog, "\n") {
		if strings.TrimSpace(line) == heading {
			return "", fmt.Errorf("%s %s is already in its CHANGELOG.md: a release is never made twice", tool, version)
		}
	}
	section := heading + "\n\n" + notes + "\n"
	if i := strings.Index(changelog, "\n## "); i >= 0 {
		return changelog[:i+1] + section + "\n" + changelog[i+1:], nil
	}
	return strings.TrimRight(changelog, "\n") + "\n\n" + section, nil
}

var datePattern = regexp.MustCompile(`^\d{8}$`)

// nextTag is v0.<date>.N, N one more than the highest of that date among tags, starting at 0.
func nextTag(date string, tags []string) (string, error) {
	if !datePattern.MatchString(date) {
		return "", fmt.Errorf("date %q is not YYYYMMDD", date)
	}
	prefix := "v0." + date + "."
	next := 0
	for _, tag := range tags {
		if n, err := strconv.Atoi(strings.TrimPrefix(tag, prefix)); strings.HasPrefix(tag, prefix) && err == nil && n >= next {
			next = n + 1
		}
	}
	return prefix + strconv.Itoa(next), nil
}

// Plan decides a release: each tool with change files raised by the largest of them, its notes in its changelog,
// and the tag. A change file for a tool that does not exist, or a version already released, refuses it.
func Plan(tools map[string]Tool, changes map[string][]Change, date string, tags []string) (*Release, error) {
	if len(changes) == 0 {
		return nil, fmt.Errorf("no change files: nothing to release")
	}
	tag, err := nextTag(date, tags)
	if err != nil {
		return nil, err
	}
	release := &Release{Tag: tag, Tools: map[string]Raised{}}
	for name, files := range changes {
		tool, ok := tools[name]
		if !ok {
			return nil, fmt.Errorf("changes/%s: there is no tool cmd/%s", name, name)
		}
		sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
		largest, notes := Bump(0), []string{}
		for _, file := range files {
			bump, text, err := parseChange(name, file)
			if err != nil {
				return nil, err
			}
			largest = max(largest, bump)
			notes = append(notes, text)
		}
		version, err := raise(tool.Version, largest)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		joined := strings.Join(notes, "\n\n")
		changelog, err := withSection(name, tool.Changelog, version, joined)
		if err != nil {
			return nil, err
		}
		release.Tools[name] = Raised{Version: version, Changelog: changelog, Notes: joined}
	}
	return release, nil
}

// names are the raised tools, sorted.
func (r *Release) names() []string {
	names := make([]string, 0, len(r.Tools))
	for name := range r.Tools {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// CommitMessage names the tag and each raised tool's new version.
func (r *Release) CommitMessage() string {
	lines := []string{"Release " + r.Tag, ""}
	for _, name := range r.names() {
		lines = append(lines, name+" "+r.Tools[name].Version)
	}
	return strings.Join(lines, "\n") + "\n"
}

// TagMessage is the annotated tag's message, which the GitHub Release takes as its notes: a section per raised tool.
func (r *Release) TagMessage() string {
	parts := []string{"agent-factory-tooling " + r.Tag}
	for _, name := range r.names() {
		raised := r.Tools[name]
		parts = append(parts, "## "+name+" "+raised.Version+"\n\n"+raised.Notes)
	}
	return strings.Join(parts, "\n\n") + "\n"
}

var versionConst = regexp.MustCompile(`const Version = "([^"]*)"`)

// readVersion is the Version constant in a version.go.
func readVersion(source string) (string, error) {
	found := versionConst.FindAllStringSubmatch(source, -1)
	if len(found) != 1 {
		return "", fmt.Errorf("version.go must hold exactly one `const Version = \"...\"`, found %d", len(found))
	}
	return found[0][1], nil
}

// writeVersion is version.go with its Version set to version.
func writeVersion(source, version string) string {
	return versionConst.ReplaceAllLiteralString(source, `const Version = "`+version+`"`)
}
