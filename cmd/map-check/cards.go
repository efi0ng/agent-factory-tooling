package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const mapDir = "docs/map"

// removed.md records what was taken out of the map; it is not a card.
var notCards = map[string]bool{"README.md": true, "removed.md": true}

var sections = []string{"What it is", "Runs on", "Used by", "Touches", "Gotchas", "Removed"}

// retiredSection is no longer required, but a card that has it must keep it right before Gotchas, where older
// cards put it.
const retiredSection = "Standing decisions"

var (
	frontRe    = regexp.MustCompile(`(?s)\A---\r?\n(.*?)\r?\n---\r?\n`)
	linkRe     = regexp.MustCompile(`\]\(([^)\s]+)\)`)
	verifiedRe = regexp.MustCompile(`(?m)^verified:\s*(\S+)`)
	pathsRe    = regexp.MustCompile(`(?m)^paths:[ \t]*\n((?:[ \t]+-[^\n]*(?:\n|$))*)`)
	pathItemRe = regexp.MustCompile(`(?m)^[ \t]+-\s+(\S.*?)\s*$`)
	headingRe  = regexp.MustCompile(`(?m)^## (.+?)\s*$`)
	commentRe  = regexp.MustCompile(`(?s)<!--.*?-->`)
	markerRe   = regexp.MustCompile(`^(<{7}|>{7}|\|{7})( |$)`)
)

// Card is one file of docs/map/; the JSON names are what `cards --json` prints.
type Card struct {
	Name           string   `json:"name"` // file name, e.g. "job-runner.md"
	Text           string   `json:"text"`
	HasFrontMatter bool     `json:"has_front_matter"`
	Paths          []string `json:"paths"`
	Verified       string   `json:"verified"` // "" when missing
	Sections       []string `json:"sections"` // the "## " headings, in order

	empty []string // the sections with nothing in them
}

// Links are the relative links to other map files (no web links, no anchors).
func (c Card) Links() []string {
	links := []string{}
	for _, match := range linkRe.FindAllStringSubmatch(c.Text, -1) {
		target := match[1]
		if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "#") {
			continue
		}
		if file, _, _ := strings.Cut(target, "#"); file != "" {
			links = append(links, file)
		}
	}
	return links
}

// VerifiedCount is how many `verified:` lines the front matter has (one is allowed).
func (c Card) VerifiedCount() int {
	front := frontRe.FindStringSubmatch(c.Text)
	if front == nil {
		return 0
	}
	return len(verifiedRe.FindAllString(front[1], -1))
}

// ConflictMarkers are the lines an unresolved merge leaves: a `<<<<<<<`, `>>>>>>>` or `|||||||` line, and a
// `=======` line between an opening and a closing marker (a lone one is a heading underline).
func (c Card) ConflictMarkers() []string {
	found := []string{}
	open := false
	for i, line := range strings.Split(c.Text, "\n") {
		line = strings.TrimRight(line, " \t")
		isMarker := markerRe.MatchString(line)
		if isMarker || (open && line == "=======") {
			found = append(found, fmt.Sprintf("%s: line %d is a conflict marker (%s)", c.Name, i+1, line))
		}
		if isMarker && line[0] == '<' {
			open = true
		} else if isMarker && line[0] == '>' {
			open = false
		}
	}
	return found
}

func findAll(re *regexp.Regexp, text string) []string {
	found := []string{}
	for _, match := range re.FindAllStringSubmatch(text, -1) {
		found = append(found, match[1])
	}
	return found
}

func parseCard(name, text string) Card {
	front := frontRe.FindStringSubmatchIndex(text)
	block, body := "", text
	if front != nil {
		block, body = text[front[2]:front[3]], text[front[1]:]
	}
	card := Card{Name: name, Text: text, HasFrontMatter: front != nil, Paths: []string{}}
	if m := verifiedRe.FindStringSubmatch(block); m != nil {
		card.Verified = m[1]
	}
	if m := pathsRe.FindStringSubmatch(block + "\n"); m != nil {
		card.Paths = findAll(pathItemRe, m[1])
	}
	card.Sections = findAll(headingRe, body)
	card.empty = emptySections(body)
	return card
}

// emptySections names the sections whose text is only blank lines and HTML comments.
func emptySections(body string) []string {
	found := []string{}
	heads := headingRe.FindAllStringSubmatchIndex(body, -1)
	for i, head := range heads {
		end := len(body)
		if i+1 < len(heads) {
			end = heads[i+1][0]
		}
		if strings.TrimSpace(commentRe.ReplaceAllString(body[head[1]:end], "")) == "" {
			found = append(found, body[head[2]:head[3]])
		}
	}
	return found
}

// readText reads a file with newlines normalised to LF.
func readText(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(string(data)), nil
}

func loadCards(root string) ([]Card, error) {
	folder := filepath.Join(root, mapDir)
	entries, err := os.ReadDir(folder)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") && !notCards[entry.Name()] {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	cards := []Card{}
	for _, name := range names {
		text, err := readText(filepath.Join(folder, name))
		if err != nil {
			return nil, err
		}
		cards = append(cards, parseCard(name, text))
	}
	return cards, nil
}

// indexLinks are the card files the index links to.
func indexLinks(root string) (map[string]bool, error) {
	text, err := readText(filepath.Join(root, mapDir, "README.md"))
	if err != nil {
		return nil, err
	}
	links := map[string]bool{}
	for _, target := range findAll(linkRe, text) {
		if strings.HasSuffix(target, ".md") && !strings.Contains(target, "/") {
			links[target] = true
		}
	}
	return links, nil
}

// covers is true when changed (a repo-relative file) is the path or lies inside it.
func covers(cardPath, changed string) bool {
	base := strings.TrimRight(cardPath, "/")
	return changed == base || strings.HasPrefix(changed, base+"/")
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
