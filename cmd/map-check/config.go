package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

const configFile = "map.toml"

// optionalSection is a card section a repository can switch on in map.toml. The list's order is the order the
// sections take on a card, after the required ones.
type optionalSection struct{ key, heading string }

var optionalSections = []optionalSection{{"quality", "Quality"}}

var (
	keyLineRe = regexp.MustCompile(`^([A-Za-z0-9_-]+)\s*=`)
	listRe    = regexp.MustCompile(`^sections\s*=\s*\[\s*(|"[^"]*"(\s*,\s*"[^"]*")*)\s*\]$`)
	quotedRe  = regexp.MustCompile(`"([^"]*)"`)
)

// loadConfig reads docs/map/map.toml: the one key `sections = ["quality"]`. It returns the card sections to
// expect (the required ones, then the switched-on optional ones) and the file's problems. No file means no
// optional sections.
func loadConfig(root string) ([]string, []string, error) {
	want := append([]string{}, sections...)
	text, err := readText(filepath.Join(root, mapDir, configFile))
	if err != nil {
		if exists(filepath.Join(root, mapDir, configFile)) {
			return nil, nil, err
		}
		return want, nil, nil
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
	for _, optional := range optionalSections {
		if on[optional.key] {
			want = append(want, optional.heading)
		}
	}
	return want, problems, nil
}

func isOptional(key string) bool {
	for _, optional := range optionalSections {
		if optional.key == key {
			return true
		}
	}
	return false
}
