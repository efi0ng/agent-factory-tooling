package local

import (
	"slices"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// blockedPrefix starts the session of a line made from a terminal's `blocked` status: it has none of its own.
const blockedPrefix = "terminal:"

// boxPrefix starts the title of the line for a question box the record shows.
const boxPrefix = "Question box: "

// Open is what one session waits on the owner for, worked out from its record.
//
// The questions are the format in the agent's messages. A question has its key and stays until an answer, a dismissal
// or the agent's `Settled: <key>` clears it, however many prompts the owner types and messages the agent sends; asked
// again under its key it keeps its place and its first time. A last-message line the agent gave no key (a plain line
// that ends in a question mark, or a marked message whose questions cannot be read) lasts until the agent's next
// message. An answer this program typed clears its own question however the session records it; one it typed or
// dismissed long ago is in cleared, which holds a question asked no later than the clearing.
func Open(t Terminal, rec Record, deliveries []Delivery, cleared []Clearing) []needsyou.Question {
	own := ownEntries(rec, deliveries)
	var open []needsyou.Question
	lasting := map[string]bool{} // keys of the lines that go at the agent's next message
	for i, e := range rec.Events {
		switch {
		case !e.Prompt:
			open = slices.DeleteFunc(open, func(q needsyou.Question) bool { return lasting[q.AgentKey] })
			clear(lasting)
			block, isBlock := ParseBlock(e.Text)
			for _, key := range block.Settled {
				open = slices.DeleteFunc(open, func(q needsyou.Question) bool { return q.AgentKey == key })
			}
			var asked []needsyou.Question
			switch {
			case isBlock:
				for _, a := range block.Questions {
					asked = append(asked, fromAsked(t, rec, a, e.At))
				}
			case block.Marked:
				// The marker is a deliberate ask, so it shows even where no question can be read.
				title, ctx := MarkedMessage(e.Text, block)
				asked = append(asked, lastLine(t, rec, title, ctx, e.At))
				lasting[asked[0].AgentKey] = true
			default:
				if title, ctx, ok := PlainQuestion(e.Text); ok {
					asked = append(asked, lastLine(t, rec, title, ctx, e.At))
					lasting[asked[0].AgentKey] = true
				}
			}
			for _, q := range asked {
				if slices.ContainsFunc(cleared, func(c Clearing) bool { return c.Session == rec.Session && c.Key == q.AgentKey && !e.At.After(c.At) }) {
					continue
				}
				if !rec.Certain {
					q.Kind, q.Why = needsyou.KindGoToTab, strings.TrimSpace("Answer in its tab: another session shares its folder. "+q.Why)
				}
				if j := slices.IndexFunc(open, func(o needsyou.Question) bool { return o.AgentKey == q.AgentKey }); j >= 0 {
					q.AskedAt = open[j].AskedAt
					open[j] = q
				} else {
					open = append(open, q)
				}
			}
		case own[i] != nil:
			open = slices.DeleteFunc(open, func(q needsyou.Question) bool { return q.AgentKey == own[i].Key })
		}
	}
	if n := len(rec.Events); n > 0 && !rec.Events[n-1].Prompt && rec.Events[n-1].Box != "" {
		// The session ends in a question box: a line that only goes to the tab. It stands in for the line made from the
		// terminal's blocked status (see work), so the line's title does not change as the status does.
		title := boxPrefix + rec.Events[n-1].Box
		open = append(open, needsyou.Question{Session: rec.Session, AgentKey: title, Title: title,
			Why: "It waits in its tab; only you can answer there.", Group: needsyou.GroupNow, AskedAt: rec.Events[n-1].At, Where: t.Address, Kind: needsyou.KindGoToTab})
	}
	return open
}

// lastLine is the line for a last message without the format's questions: its key comes from its title.
func lastLine(t Terminal, rec Record, title, ctx string, at time.Time) needsyou.Question {
	key := DerivedKey(title)
	return needsyou.Question{Session: rec.Session, AgentKey: key, Issue: IssueOf(key), Title: title, Why: ctx, Group: needsyou.GroupNow,
		AskedAt: at, Where: t.Address, Kind: needsyou.QuestionKind, Asked: true}
}

// ownEntries matches, in order, each prompt of the record that this program typed with the delivery that typed it: the
// result is by event index. A prompt matches at most one delivery and a delivery at most one prompt.
func ownEntries(rec Record, deliveries []Delivery) map[int]*Delivery {
	out := map[int]*Delivery{}
	used := map[int]bool{}
	for i, e := range rec.Events {
		if !e.Prompt {
			continue
		}
		for j := range deliveries {
			d := &deliveries[j]
			if used[j] || d.Session != rec.Session || !SameText(d.Text, e.Text) || (!e.At.IsZero() && e.At.Before(d.IntentAt.Add(-2*time.Second))) {
				continue
			}
			used[j], out[i] = true, d
			break
		}
	}
	return out
}

func fromAsked(t Terminal, rec Record, a Asked, at time.Time) needsyou.Question {
	q := needsyou.Question{Session: rec.Session, AgentKey: a.Key, Title: a.Title, Issue: IssueOf(a.Key), Why: a.Why, Options: a.Options,
		Group: needsyou.GroupNow, AskedAt: at, Where: t.Address, Kind: needsyou.QuestionKind, Asked: true}
	if a.Later != "" {
		q.Group, q.Why = needsyou.GroupLater, strings.TrimSpace("Later: "+a.Later+". "+a.Why)
	}
	return q
}

// Blocked is the line for a terminal that waits on a permission prompt or a question box: it only goes to the tab.
func Blocked(t Terminal) needsyou.Question {
	what := strings.TrimSpace(t.StatusMsg)
	if what == "" {
		what = "waits for you"
	}
	title := what
	if t.StatusKind != "" {
		title = strings.ToUpper(t.StatusKind[:1]) + t.StatusKind[1:] + ": " + what
	}
	return needsyou.Question{Session: blockedPrefix + t.Address, AgentKey: title, Title: title, Why: "It waits in its tab; only you can answer there.",
		Group: needsyou.GroupNow, AskedAt: t.StatusAt, Where: t.Address, Kind: needsyou.KindGoToTab}
}
