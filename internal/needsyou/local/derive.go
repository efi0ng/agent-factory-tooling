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
// The questions are the format at the end of the agent's last message; failing that a last message that ends in a
// question (a plain line); a message with the marker whose questions cannot be read is one plain line too, with the
// message as context (a marker block that also holds readable questions lists only those). A prompt the owner typed in the tab clears all of them (the agent asks again if it still
// needs one); an answer this program typed clears its own question only, however the session records it. A persistent
// session (a long-running manager's) keeps what it asked until `Settled:` or an answer clears it, one question at a time, and an owner's
// prompt clears nothing; it reads no plain lines, but does list a marked message it cannot read.
func Open(t Terminal, rec Record, persistent bool, deliveries []Delivery) []needsyou.Question {
	own := ownEntries(rec, deliveries)
	var open []needsyou.Question
	for i, e := range rec.Events {
		switch {
		case !e.Prompt:
			if !persistent {
				open = nil
			}
			block, isBlock := ParseBlock(e.Text)
			for _, title := range block.Settled {
				open = slices.DeleteFunc(open, func(q needsyou.Question) bool { return q.Title == title })
			}
			var asked []needsyou.Question
			switch {
			case isBlock:
				for _, a := range block.Questions {
					asked = append(asked, fromAsked(t, rec, a, e.At))
				}
			case block.Marked && len(block.Settled) == 0:
				// The marker is a deliberate ask, so it shows even where plain lines do not (a persistent session).
				title, ctx := MarkedMessage(e.Text, block)
				asked = append(asked, needsyou.Question{Session: rec.Session, Title: title, Why: ctx, Group: needsyou.GroupNow,
					AskedAt: e.At, Where: t.Address, Kind: needsyou.QuestionKind})
			case !persistent:
				if title, ctx, ok := PlainQuestion(e.Text); ok {
					asked = append(asked, needsyou.Question{Session: rec.Session, Title: title, Why: ctx, Group: needsyou.GroupNow,
						AskedAt: e.At, Where: t.Address, Kind: needsyou.QuestionKind})
				}
			}
			for _, q := range asked {
				if !rec.Certain {
					q.Kind, q.Why = needsyou.KindGoToTab, strings.TrimSpace("Answer in its tab: another session shares its folder. "+q.Why)
				}
				if j := slices.IndexFunc(open, func(o needsyou.Question) bool { return o.Title == q.Title }); j >= 0 {
					q.AskedAt = open[j].AskedAt
					open[j] = q
				} else {
					open = append(open, q)
				}
			}
		case own[i] != nil:
			open = slices.DeleteFunc(open, func(q needsyou.Question) bool { return q.Title == own[i].Title })
		case e.Owner && !persistent:
			open = nil
		}
	}
	if n := len(rec.Events); n > 0 && !rec.Events[n-1].Prompt && rec.Events[n-1].Box != "" {
		// The session ends in a question box: a line that only goes to the tab. It stands in for the line made from the
		// terminal's blocked status (see work), so the line's title does not change as the status does.
		open = append(open, needsyou.Question{Session: rec.Session, Title: boxPrefix + rec.Events[n-1].Box,
			Why: "It waits in its tab; only you can answer there.", Group: needsyou.GroupNow, AskedAt: rec.Events[n-1].At, Where: t.Address, Kind: needsyou.KindGoToTab})
	}
	return open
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
	q := needsyou.Question{Session: rec.Session, Title: a.Title, Issue: a.Issue, Why: a.Why, Options: a.Options,
		Group: needsyou.GroupNow, AskedAt: at, Where: t.Address, Kind: needsyou.QuestionKind}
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
	return needsyou.Question{Session: blockedPrefix + t.Address, Title: title, Why: "It waits in its tab; only you can answer there.",
		Group: needsyou.GroupNow, AskedAt: t.StatusAt, Where: t.Address, Kind: needsyou.KindGoToTab}
}
