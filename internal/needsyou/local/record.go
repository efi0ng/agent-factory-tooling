package local

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// Event is one thing a session's record says happened, in order: a message of the agent (Text is what it ends in, empty
// when it ends in a tool call; Box when that call is a question box) or a prompt (Owner when the record has it as a person's own, not a note, a notification,
// another agent's message or a scheduled prompt).
type Event struct {
	Prompt bool
	Owner  bool
	At     time.Time
	Text   string
	Box    string // a question box the message ended in (a tool call that waits for the owner): its question
}

// Record is a session as its harness wrote it. Certain is false when more than one live terminal could own it.
type Record struct {
	Session string
	Events  []Event
	Certain bool
}

// Reader finds the record of a terminal's session. peers are every live terminal on this computer. An error means the
// record could not be read now; the caller keeps the session's questions.
type Reader interface {
	Agent() string // the name hc gives the program: claude-code, opencode, pi
	Read(ctx context.Context, t Terminal, peers []Terminal, all bool) (Record, error)
}

var hcTagRe = regexp.MustCompile(`^\s*<hc[\s>]`)

// FromHC says the text is one `hc` typed itself: a note or a tagged send. It never counts as the owner's.
func FromHC(text string) bool { return hcTagRe.MatchString(text) }

// SameText compares prompt texts the way a record keeps them: line ends and outer blanks do not matter.
func SameText(a, b string) bool { return norm(a) == norm(b) }

func norm(s string) string { return strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")) }

// lastEnds is the text of the last message of the agent, and whether the record ends there: nothing after it is a
// prompt. i is its index.
func lastMessage(events []Event) (i int, ok bool) {
	for i = len(events) - 1; i >= 0; i-- {
		if !events[i].Prompt {
			return i, true
		}
	}
	return -1, false
}

// sameDir compares folders as the harnesses and hc spell them: slash style and, on Windows, case do not matter.
func sameDir(a, b string) bool {
	f := func(s string) string {
		return strings.ToLower(strings.TrimRight(strings.ReplaceAll(s, "\\", "/"), "/"))
	}
	return f(a) == f(b)
}

// alone says no other live terminal of the same program shares t's folder.
func alone(t Terminal, peers []Terminal) bool {
	for _, p := range peers {
		if p.Address != t.Address && p.Agent == t.Agent && sameDir(p.Cwd, t.Cwd) {
			return false
		}
	}
	return true
}
