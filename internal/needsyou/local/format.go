// Package local is what runs on one of the owner's computers (or on a pod) for needs-you: it reads the sessions that
// agents run in, works out what each one waits on the owner for, sends that list to the service, types the owner's
// answers into the sessions and prints the merged list. Nothing here asks the agent for anything: the agent only ends
// a message in the format below.
package local

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Asked is one question read from the format.
type Asked struct {
	Title, Issue, Why, Later string
	Options                  []needsyou.Option
}

// Block is what the format at the end of a message holds: its questions, and the titles it says are settled. Marked is
// true when the message has the `**Needs you**` marker at all, and Lead is the first line after it, stripped of
// markup: what titles a marked message that holds no question or settled title.
type Block struct {
	Questions []Asked
	Settled   []string
	Marked    bool
	Lead      string
}

var (
	markerRe  = regexp.MustCompile(`^\s*\*\*\s*Needs you\s*\*\*\s*$`)
	fieldRe   = regexp.MustCompile(`^\s*\*\*\s*(Question|Issue|Why|Later|Settled)(?:\s+[A-Za-z])?\s*:?\s*\*\*\s*:?\s*(.*)$`)
	optionRe  = regexp.MustCompile(`^\s*\d+[.)]\s+(.*)$`)
	boldRe    = regexp.MustCompile(`^\*\*(.+?)\*\*\s*:?\s*(.*)$`)
	recommend = regexp.MustCompile(`(?i)\s*\(recommended\)\s*`)
	ruleRe    = regexp.MustCompile(`^\s*(-{3,}|\*{3,}|_{3,})\s*$`)
)

// ParseBlock reads the owner-question format from the end of text: from the last `**Needs you**` line outside a code
// fence. Lettered questions (`**Question A:**`), `**Later:**` and `**Settled:**` are read; an answer's `(recommended)`
// marks it. ok is false when there is no block or it holds no question or settled title (Marked still says whether the
// marker was there).
func ParseBlock(text string) (b Block, ok bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	start, fenced := -1, false
	for i, l := range lines {
		switch {
		case strings.HasPrefix(strings.TrimSpace(l), "```"):
			fenced = !fenced
		case !fenced && markerRe.MatchString(l):
			start = i
		}
	}
	if start < 0 {
		return Block{}, false
	}
	b.Marked = true
	var cur *Asked
	var inWhy bool
	flush := func() {
		if cur != nil && cur.Title != "" {
			b.Questions = append(b.Questions, *cur)
		}
		cur, inWhy = nil, false
	}
	for _, l := range lines[start+1:] {
		if b.Lead == "" && !ruleRe.MatchString(l) {
			b.Lead = strings.TrimSpace(strings.Trim(strings.ReplaceAll(strings.TrimSpace(l), "**", ""), "*_#> "))
		}
		if ruleRe.MatchString(l) || strings.TrimSpace(l) == "" {
			inWhy = false
			continue
		}
		if m := fieldRe.FindStringSubmatch(l); m != nil {
			v := strings.TrimSpace(m[2])
			switch m[1] {
			case "Question":
				flush()
				cur = &Asked{Title: v}
			case "Settled":
				if v != "" {
					b.Settled = append(b.Settled, v)
				}
			case "Issue", "Why", "Later":
				if cur == nil {
					continue
				}
				switch m[1] {
				case "Issue":
					cur.Issue = v
				case "Why":
					cur.Why, inWhy = v, true
				case "Later":
					cur.Later = v
				}
			}
			continue
		}
		if cur == nil {
			continue
		}
		if m := optionRe.FindStringSubmatch(l); m != nil {
			cur.Options = append(cur.Options, parseOption(m[1]))
			inWhy = false
		} else if inWhy {
			cur.Why += " " + strings.TrimSpace(l)
		}
	}
	flush()
	return b, len(b.Questions) > 0 || len(b.Settled) > 0
}

// MarkedMessage is the one line for a message that has the `**Needs you**` marker but holds no question or settled
// title that ParseBlock can read: the first line after the marker is the title (it is the same on every run, so the
// line is not sent again and an answer still matches it) and the message, cut at its front, the context.
func MarkedMessage(text string, b Block) (title, context string) {
	title = cutFront(b.Lead, 160)
	if title == "" {
		title = "Needs you: read its message"
	}
	return title, cutFront(strings.TrimSpace(text), 1200)
}

func parseOption(s string) needsyou.Option {
	var label, detail string
	if m := boldRe.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		label, detail = m[1], m[2]
	} else if a, b, found := strings.Cut(s, ":"); found {
		label, detail = a, b
	} else {
		label = s
	}
	label = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(label), ":"))
	o := needsyou.Option{Detail: strings.TrimSpace(detail)}
	if recommend.MatchString(label) {
		o.Recommended = true
		label = strings.TrimSpace(recommend.ReplaceAllString(label, " "))
	}
	o.Label = label
	return o
}

var sentenceStartRe = regexp.MustCompile(`[.!?:;]\s+`)

// PlainQuestion is the question a message without the format asks, when its last line ends in a question mark: the
// last sentence is the title, the tail of the message the context.
func PlainQuestion(text string) (title, context string, ok bool) {
	text = strings.TrimSpace(text)
	if text == "" || strings.HasSuffix(text, "```") {
		return "", "", false
	}
	lines := strings.Split(text, "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	last = strings.TrimLeft(last, "> *-_#0123456789.) ")
	last = strings.Trim(last, "*_ ")
	if !strings.HasSuffix(last, "?") {
		return "", "", false
	}
	if ends := sentenceStartRe.FindAllStringIndex(strings.TrimSuffix(last, "?"), -1); len(ends) > 0 {
		last = last[ends[len(ends)-1][1]:]
	}
	return cutFront(last, 160), cutFront(text, 1200), true
}

// cutFront keeps the last n runes of s.
func cutFront(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return "..." + string(r[len(r)-n:])
}
