package main

import (
	"fmt"
	"regexp"
	"strings"
)

// The commit-message rules. Each takes one commit and returns what it refuses; none reads git or the disk, so a
// rule's test builds the subject by hand. Which rules a commit gets is rulesFor's.

const (
	ruleCardLine     = "card-line"
	ruleCardFiles    = "card-checked-files"
	ruleIssueLine    = "issue-line"
	ruleClosingWord  = "closing-word"
	ruleCoAuthor     = "co-authored-by"
	ruleCardReviewed = "card-reviewed-branch"
)

// finding is one refusal: the rule, the line or file it is about, and the fix in a few words.
type finding struct{ rule, where, fix string }

// subject is a commit as the rules see it.
type subject struct {
	message string          // LF newlines, git's comment lines already removed
	branch  string          // "" when HEAD is detached
	changed []string        // the files the commit changes (read only when the message has a `Card-checked:` line)
	cards   map[string]bool // the map's card file names
}

type rule func(subject, commitRules) []finding

// rulesFor is the rules a commit gets: a merge's message is git's, so only the card lines (a, f); an author the
// issue-line rules do not bind (the owner) gets the card-line rules (a, b, f) too.
func rulesFor(merge, agent bool) []rule {
	switch {
	case merge:
		return []rule{cardLines, cardReviewedBranch}
	case !agent:
		return []rule{cardLines, cardCheckedFiles, cardReviewedBranch}
	}
	return []rule{cardLines, cardCheckedFiles, issueLine, closingWord, coAuthor, cardReviewedBranch}
}

// (a) A `Card-checked:` or `Card-reviewed:` line names exactly one existing card. Read raw: the tool's own
// readers skip a line of several words as prose, which would let the line through to fail at submit.
func cardLines(s subject, _ commitRules) []finding {
	found := []finding{}
	for _, key := range []string{"Card-checked", "Card-reviewed"} {
		for _, value := range trailerLines(s.message, key) {
			name, ok := cardName(value)
			if len(strings.Fields(value)) != 1 || !ok || !s.cards[name] {
				found = append(found, finding{ruleCardLine, strings.TrimSpace(key + ": " + value), "name one existing card: docs/map/<card>.md"})
			}
		}
	}
	return found
}

// (b) A commit with a `Card-checked:` line changes only the paths the rules allow: the line is the steward's, or
// a quick fix's own commit after the fix, never a code commit's.
func cardCheckedFiles(s subject, r commitRules) []finding {
	if len(trailerLines(s.message, "Card-checked")) == 0 {
		return nil
	}
	found := []finding{}
	for _, file := range s.changed {
		if !hasAnyPrefix(file, r.cardCheckedPaths) {
			found = append(found, finding{ruleCardFiles, file, "drop the Card-checked line, or commit it apart from the code"})
		}
	}
	return found
}

// (c) The last line is the issue line. Git's comment lines are gone already; trailing blank lines and a
// `(cherry picked from commit ...)` line are skipped. Not on an audit branch, and not for a message a tool writes
// in a fixed form (exempt_subject).
func issueLine(s subject, r commitRules) []finding {
	if strings.HasPrefix(s.branch, r.auditPrefix) || r.exemptSubject.MatchString(firstLine(s.message)) {
		return nil
	}
	last := lastLine(s.message)
	if r.issueLine.MatchString(last) {
		return nil
	}
	return []finding{{ruleIssueLine, orPlaceholder(last, "(no last line)"), "end the message with the issue line (Part of <key>)"}}
}

// (d) No closing word followed by an issue key. A "completes" word passes unless the key is the plan's (from the
// branch); with no plan key in the branch it passes for any key.
func closingWord(s subject, r commitRules) []finding {
	plan := ""
	if m := r.planBranch.FindStringSubmatch(s.branch); m != nil {
		plan = strings.ToLower(m[1])
	}
	found := []finding{}
	for _, m := range r.closing.FindAllStringSubmatch(s.message, -1) {
		if r.completes[strings.ToLower(m[1])] && strings.ToLower(m[2]) != plan {
			continue
		}
		found = append(found, finding{ruleClosingWord, m[0], "write `Part of " + m[2] + "`; only the plan's pull request closes a plan"})
	}
	return found
}

var coAuthorRe = regexp.MustCompile(`(?mi)^Co-Authored-By:.*$`)

// (e) No `Co-Authored-By` line.
func coAuthor(s subject, _ commitRules) []finding {
	found := []finding{}
	for _, line := range coAuthorRe.FindAllString(s.message, -1) {
		found = append(found, finding{ruleCoAuthor, strings.TrimSpace(line), "delete the line"})
	}
	return found
}

// (f) `Card-reviewed:` only on an audit branch.
func cardReviewedBranch(s subject, r commitRules) []finding {
	if strings.HasPrefix(s.branch, r.auditPrefix) {
		return nil
	}
	found := []finding{}
	for _, value := range trailerLines(s.message, "Card-reviewed") {
		found = append(found, finding{ruleCardReviewed, strings.TrimSpace("Card-reviewed: " + value), "delete the line: only the map audit's branch " + r.auditPrefix + "* carries it"})
	}
	return found
}

var cherryPickRe = regexp.MustCompile(`^\(cherry picked from commit [0-9a-f]+\)$`)

// lastLine is the message's last line as git keeps it: CRLF read as LF, trailing blank lines and cherry-pick
// lines skipped.
func lastLine(message string) string {
	lines := strings.Split(strings.ReplaceAll(message, "\r\n", "\n"), "\n")
	for len(lines) > 0 {
		line := strings.TrimRight(lines[len(lines)-1], " \t\r")
		if line != "" && !cherryPickRe.MatchString(line) {
			return line
		}
		lines = lines[:len(lines)-1]
	}
	return ""
}

func firstLine(message string) string {
	first, _, _ := strings.Cut(strings.TrimLeft(message, "\r\n"), "\n")
	return strings.TrimRight(first, " \t\r")
}

func orPlaceholder(text, placeholder string) string {
	if text == "" {
		return placeholder
	}
	return text
}

// judge runs the rules a commit gets and returns every finding, in rule order.
func judge(s subject, r commitRules, merge, agent bool) []finding {
	found := []finding{}
	for _, rule := range rulesFor(merge, agent) {
		found = append(found, rule(s, r)...)
	}
	return found
}

func (f finding) String() string {
	return fmt.Sprintf("message: %s: %s\n  fix: %s", f.rule, f.where, f.fix)
}
