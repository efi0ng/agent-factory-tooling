package local

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

const (
	// seenWithin is how long a typed answer may stay missing from the session's record before it is called not
	// delivered (the session may have been closed on it).
	seenWithin = 2 * time.Minute
	// keepDeliveries is how long what was typed is remembered, to tell the program's own prompts from the owner's.
	keepDeliveries = 7 * 24 * time.Hour
)

// deliverPhase takes the answers waiting for this source and types each into the session that asked, once. Under its
// own lock, so an overlapping run never types: it skips. An answer reads "sent" until its prompt shows in the session's
// record, then it is confirmed and goes; one that cannot be delivered is confirmed as failed, with the reason, and the
// service keeps its text.
//
// The order is what keeps an answer from being typed twice: collect; write the intent; type; write "typed"; and only
// when the record shows the prompt, confirm. A run that stops after any of these finds its place in answers.json.
func (s *Syncer) deliverPhase(ctx context.Context, snap snapshot) {
	lock, held, err := s.Store.TryLock("deliver.lock")
	if err != nil || held {
		if err != nil {
			s.log().Warn("the delivery lock could not be taken", "err", err)
		}
		return
	}
	defer lock.Release()
	answers, err := s.Bus.Collect(ctx)
	if err != nil {
		s.log().Warn("the answers could not be collected", "err", err)
		return
	}
	d, err := s.Store.Deliveries()
	if err != nil {
		s.log().Warn("what was typed could not be read; nothing is typed", "err", err)
		return
	}
	save := func() {
		d.Entries = slices.DeleteFunc(d.Entries, func(e Delivery) bool { return s.now().Sub(e.IntentAt) > keepDeliveries })
		if err := s.Store.SaveDeliveries(d); err != nil {
			s.log().Error("what was typed could not be kept", "err", err)
		}
	}
	for _, a := range answers {
		i := slices.IndexFunc(d.Entries, func(e Delivery) bool { return e.ID == a.ID && e.AnswerAt.Equal(a.At) })
		switch {
		case i < 0:
			s.type_(ctx, snap, a, &d, save)
		case d.Entries[i].Done:
			s.confirm(ctx, a, true, "") // confirmed once and collected again
		case s.seen(snap, d.Entries[i]):
			d.Entries[i].Phase = PhaseTyped
			if s.confirm(ctx, a, true, "") {
				d.Entries[i].Done = true
				d.clear(a.Session, a.AgentKey, d.Entries[i].IntentAt)
			}
			save()
		case d.Entries[i].Phase == PhaseTyping:
			// A run stopped before it typed, or after typing and before it wrote that down: the record does not show it.
			if s.confirm(ctx, a, false, "interrupted before it was typed; send it again") {
				d.Entries = slices.Delete(d.Entries, i, i+1)
			}
			save()
		case s.now().Sub(d.Entries[i].TypedAt) > seenWithin:
			if s.confirm(ctx, a, false, "typed, but it did not show in the session") {
				d.Entries = slices.Delete(d.Entries, i, i+1)
			}
			save()
		}
	}
}

func (s *Syncer) confirm(ctx context.Context, a needsyou.Answer, delivered bool, why string) bool {
	if err := s.Bus.Confirm(ctx, a.ID, delivered, why); err != nil {
		s.log().Warn("the service could not be told", "answer", a.ID, "err", err)
		return false
	}
	return true
}

// seen says the record shows the prompt the delivery typed.
func (s *Syncer) seen(snap snapshot, e Delivery) bool {
	rec, ok := snap.records[e.Terminal]
	if !ok || rec.Session != e.Session {
		return false
	}
	return slices.ContainsFunc(rec.Events, func(ev Event) bool {
		return ev.Prompt && SameText(ev.Text, e.Text) && (ev.At.IsZero() || !ev.At.Before(e.IntentAt.Add(-2*time.Second)))
	})
}

// type_ types a new answer into the session of the open question it answers, if that session is certain, in scope, and
// not waiting on a dialog. A dismissal types nothing: it clears the question, and a question already gone is as good.
func (s *Syncer) type_(ctx context.Context, snap snapshot, a needsyou.Answer, d *Deliveries, save func()) {
	i := slices.IndexFunc(snap.questions, func(q needsyou.Question) bool {
		return q.Session == a.Session && q.AgentKey == a.AgentKey
	})
	if i < 0 {
		s.confirm(ctx, a, a.Dismiss, "the question is no longer open in its session")
		return
	}
	q := snap.questions[i]
	if a.Dismiss {
		s.dismiss(ctx, snap, a, q, d, save)
		return
	}
	switch {
	case q.Kind == needsyou.KindPR:
		s.confirm(ctx, a, false, "a pull request is approved on GitHub")
		return
	case q.Kind != needsyou.QuestionKind:
		s.confirm(ctx, a, false, "answer in its tab")
		return
	}
	t, known := snap.terminals[q.Where]
	if !known || !s.inScope(t) {
		return // not this run's to deliver
	}
	fresh, err := s.HC.Get(ctx, t.Address)
	if err != nil {
		s.confirm(ctx, a, false, reason(err))
		return
	}
	if fresh.Blocked() {
		s.confirm(ctx, a, false, reason(ErrBlocked))
		return
	}
	typed := a.AgentKey + ": " + a.Text // the key goes with the answer, so the agent never settles another question for it
	e := Delivery{ID: a.ID, AnswerAt: a.At, Terminal: t.Address, Session: a.Session, Key: a.AgentKey, Text: typed,
		Phase: PhaseTyping, IntentAt: s.now()}
	d.Entries = slices.DeleteFunc(d.Entries, func(o Delivery) bool { return o.ID == a.ID })
	d.Entries = append(d.Entries, e)
	save()
	last := len(d.Entries) - 1
	if err := s.HC.Send(ctx, t.Address, typed); err != nil {
		if s.confirm(ctx, a, false, reason(err)) || errors.Is(err, ErrBlocked) || errors.Is(err, ErrGone) {
			d.Entries = slices.Delete(d.Entries, last, last+1)
			save()
		}
		return
	}
	d.Entries[last].Phase, d.Entries[last].TypedAt = PhaseTyped, s.now()
	save()
}

// dismiss clears the open question q without typing: the clearing is kept before the service is told, so a run that
// stops between finds the answer again and clears it again.
func (s *Syncer) dismiss(ctx context.Context, snap snapshot, a needsyou.Answer, q needsyou.Question, d *Deliveries, save func()) {
	if !q.Asked { // a pull request, a blocked terminal and a question box are not an agent's question
		s.confirm(ctx, a, false, "only a question can be dismissed; answer this one in its tab or on GitHub")
		return
	}
	if t, known := snap.terminals[q.Where]; known && !s.inScope(t) {
		return
	}
	d.clear(a.Session, a.AgentKey, s.now())
	save()
	s.confirm(ctx, a, true, "")
}
