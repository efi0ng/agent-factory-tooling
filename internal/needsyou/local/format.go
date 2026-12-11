// Package local is what runs on one of the owner's computers (or on a pod) for needs-you: it reads the sessions that
// agents run in, works out what each one waits on the owner for, sends that list to the service, types the owner's
// answers into the sessions and prints the merged list. Nothing here asks the agent for anything: the agent only ends
// a message in the format below.
package local

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Asked is one question read from the format. Key is the agent's own, or the one DerivedKey makes when it wrote none.
type Asked struct {
	Key, Title, Why, Later string
	Options                []needsyou.Option
}

// Block is what the format of a message holds: its questions, and the keys it says are settled. Marked is true when
// the message has the `**Needs you**` marker at all, and Lead is the first line after it, stripped of markup: what
// titles a marked message that holds no question or settled key.
type Block struct {
	Questions []Asked
	Settled   []string
	Marked    bool
	Lead      string
}

var (
	markerRe  = regexp.MustCompile(`^\s*\*\*\s*Needs you\s*\*\*\s*$`)
	fieldRe   = regexp.MustCompile(`^\s*\*\*\s*(Question|Key|Why|Later|Settled)(?:\s+[A-Za-z])?\s*:?\s*\*\*\s*:?\s*(.*)$`)
	optionRe  = regexp.MustCompile(`^\s*\d+[.)]\s+(.*)$`)
	boldRe    = regexp.MustCompile(`^\*\*(.+?)\*\*\s*:?\s*(.*)$`)
	recommend = regexp.MustCompile(`(?i)\s*\(recommended\)\s*`)
	ruleRe    = regexp.MustCompile(`^\s*(-{3,}|\*{3,}|_{3,})\s*$`)
)

// ParseBlock reads the owner-question format of a message. The questions are those after the last `**Needs you**`
// line outside a code fence: lettered questions (`**Question A:**`) with their `**Key:**`, `**Later:**`, and answers,
// of which `(recommended)` marks one. `**Settled:** <key>` lines count anywhere outside a code fence, with or without
// the marker. ok is false when the message holds no question and no settled key (Marked still says whether the marker
// was there).
func ParseBlock(text string) (b Block, ok bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	start, fenced := -1, false
	inFence := make([]bool, len(lines))
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fenced = !fenced
			inFence[i] = true
			continue
		}
		inFence[i] = fenced
		if fenced {
			continue
		}
		if markerRe.MatchString(l) {
			start = i
		} else if m := fieldRe.FindStringSubmatch(l); m != nil && m[1] == "Settled" {
			b.Settled = append(b.Settled, keyList(m[2])...)
		}
	}
	if start < 0 {
		return b, len(b.Settled) > 0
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
	for i := start + 1; i < len(lines); i++ {
		l := lines[i]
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
			case "Settled": // read above
			case "Why", "Later", "Key":
				if cur == nil {
					continue
				}
				switch m[1] {
				case "Key":
					cur.Key = strings.Trim(v, "` ")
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
	uniqueKeys(b.Questions)
	return b, len(b.Questions) > 0 || len(b.Settled) > 0
}

// keyList is the keys a `**Settled:**` line names: separated by spaces or commas, with or without backticks.
func keyList(v string) []string {
	var keys []string
	for _, k := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if k = strings.Trim(k, "`"); k != "" {
			keys = append(keys, k)
		}
	}
	return keys
}

// uniqueKeys gives each question its key, derived when the agent wrote none; a key a message uses again gets -2, -3, so
// two questions never become one line and the clash shows.
func uniqueKeys(qs []Asked) {
	used := map[string]int{}
	for i := range qs {
		if qs[i].Key == "" {
			qs[i].Key = DerivedKey(qs[i].Title)
		}
		used[qs[i].Key]++
		if n := used[qs[i].Key]; n > 1 {
			qs[i].Key += fmt.Sprintf("-%d", n)
		}
	}
}

// IssueOf is the issue a key starts with (`VRL-989` of `VRL-989-rules`), or "" when it starts with none.
func IssueOf(key string) string {
	if loc := issueRe.FindStringIndex(key); loc != nil && loc[0] == 0 {
		return key[:loc[1]]
	}
	return ""
}

// DerivedKey is the key of a question its agent gave none: the issue the title names, else Q, then the first and last
// words of the title, each cut to 5 lowercase letters (`Q-keep-rules`; `VRL-989-keep-rules` when the title says
// VRL-989). A word with no letter is skipped; one word gives one part.
func DerivedKey(title string) string {
	parts := []string{"Q"}
	if id := issueRe.FindString(title); id != "" {
		parts[0] = id
	}
	var words []string
	for _, f := range strings.Fields(title) {
		w := []rune(strings.ToLower(strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) {
				return r
			}
			return -1
		}, f)))
		if len(w) > 0 {
			words = append(words, string(w[:min(len(w), 5)]))
		}
	}
	if n := len(words); n > 0 {
		parts = append(parts, words[0])
		if n > 1 {
			parts = append(parts, words[n-1])
		}
	}
	return strings.Join(parts, "-")
}

// MarkedMessage is the one line for a message that has the `**Needs you**` marker but holds no question or settled
// key that ParseBlock can read: the first line after the marker is the title (it is the same on every run, so the line
// is not sent again) and the message, cut at its front, the context.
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
