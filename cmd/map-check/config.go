package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

const configFile = "map.toml"

// optionalSection is a card section a repository can switch on in map.toml. It has a fixed slot: right before
// the required section named in before, or last when that is empty. The order in map.toml does not matter.
type optionalSection struct{ key, heading, before string }

var optionalSections = []optionalSection{{"avoid", "Avoid", "Removed"}, {"quality", "Quality", ""}}

var (
	keyLineRe = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*=`)
	listRe    = regexp.MustCompile(`^sections\s*=\s*\[\s*(|"[^"]*"(\s*,\s*"[^"]*")*)\s*\]$`)
	quotedRe  = regexp.MustCompile(`"([^"]*)"`)
)

// loadConfig reads docs/map/map.toml: the one key `sections = ["avoid", "quality"]`. It returns the card
// sections to expect (the required ones with the switched-on optional ones in their slots) and the file's
// problems. No file means no optional sections.
func loadConfig(root string) ([]string, []string, error) {
	text, err := readText(filepath.Join(root, mapDir, configFile))
	if err != nil {
		if exists(filepath.Join(root, mapDir, configFile)) {
			return nil, nil, err
		}
		return wantSections(nil), nil, nil
	}
	problems := []string{}
	on := map[string]bool{}
	seenKey := false
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if key := keyLineRe.FindStringSubmatch(line); key != nil && key[1] != "sections" {
			problems = append(problems, fmt.Sprintf("%s: unknown key %q", configFile, key[1]))
			continue
		}
		if !listRe.MatchString(line) || seenKey {
			problems = append(problems, fmt.Sprintf("%s: line %d is not sections = [...]", configFile, i+1))
			continue
		}
		seenKey = true
		for _, match := range quotedRe.FindAllStringSubmatch(line, -1) {
			name := match[1]
			switch {
			case !isOptional(name):
				problems = append(problems, fmt.Sprintf("%s: unknown section %q", configFile, name))
			case on[name]:
				problems = append(problems, fmt.Sprintf("%s: section %q appears twice", configFile, name))
			default:
				on[name] = true
			}
		}
	}
	return wantSections(on), problems, nil
}

// wantSections is the required sections with the switched-on optional ones in their slots.
func wantSections(on map[string]bool) []string {
	want := []string{}
	for _, required := range append(append([]string{}, sections...), "") {
		for _, optional := range optionalSections {
			if on[optional.key] && optional.before == required {
				want = append(want, optional.heading)
			}
		}
		if required != "" {
			want = append(want, required)
		}
	}
	return want
}

func isOptional(key string) bool {
	for _, optional := range optionalSections {
		if optional.key == key {
			return true
		}
	}
	return false
}
