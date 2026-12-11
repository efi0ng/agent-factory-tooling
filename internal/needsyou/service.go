package needsyou

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
)

// callTimeout bounds one call's work on the store.
const callTimeout = 20 * time.Second

// titleMax and issueMax are the longest a title and an issue are; the context (why, option details) is cut to the
// configured length instead. A cut question is still listed.
const (
	titleMax = 200
	issueMax = 40
	whereMax = 300
)

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,63}$`)

// Options are what Open needs. Now is the clock (time.Now when nil).
type Options struct {
	Config Config
	JS     jetstream.JetStream
	Now    func() time.Time
	Log    *slog.Logger
}

// Service is the needs-you service: the bucket's only writer. Calls are served one at a time.
type Service struct {
	cfg Config
	st  *store
	now func() time.Time
	log *slog.Logger
	mu  sync.Mutex
}

// Open makes the service's bucket if it is not there.
func Open(ctx context.Context, o Options) (*Service, error) {
	if err := o.Config.Validate(); err != nil {
		return nil, err
	}
	st, err := openStore(ctx, o.JS)
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: o.Config, st: st, now: o.Now, log: o.Log}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	return s, nil
}

func refuse(format string, args ...any) Reply {
	return Reply{V: ProtocolVersion, Error: fmt.Sprintf(format, args...)}
}

func ok() Reply { return Reply{V: ProtocolVersion, OK: true} }

func digest(parts ...string) string {
	h := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(h[:8])
}

// cutText cuts s to max runes, ending in "..." when it was cut.
func cutText(s string, max int) (string, bool) {
	r := []rune(s)
	if len(r) <= max {
		return s, false
	}
	if max <= 3 {
		return string(r[:max]), true
	}
	return string(r[:max-3]) + "...", true
}

// prepare checks a question the source sent, cuts what is too long and sets its key and revision. A question is never
// dropped for being long. cut says whether any text was cut.
func (s *Service) prepare(q Question) (out Question, cut bool, err error) {
	switch {
	case strings.TrimSpace(q.Title) == "" || strings.TrimSpace(q.Session) == "" || strings.TrimSpace(q.AgentKey) == "":
		return q, false, errors.New("a question needs a session, a key and a title")
	case !slices.Contains([]string{GroupNow, GroupLater, GroupWhenever}, q.Group):
		return q, false, fmt.Errorf("question %q: the group is now, later or whenever", q.AgentKey)
	case !slices.Contains([]string{QuestionKind, KindGoToTab, KindPR}, q.Kind):
		return q, false, fmt.Errorf("question %q: the kind is question, go-to-tab or pr", q.AgentKey)
	}
	var c bool
	cutField := func(s *string, max int) {
		*s, c = cutText(*s, max)
		cut = cut || c
	}
	cutField(&q.Title, titleMax)
	cutField(&q.Issue, issueMax)
	cutField(&q.Where, whereMax)
	cutField(&q.Why, s.cfg.ContextMaxChars)
	q.Options = slices.Clone(q.Options)
	for i := range q.Options {
		cutField(&q.Options[i].Label, titleMax)
		cutField(&q.Options[i].Detail, s.cfg.ContextMaxChars)
	}
	q.Key = digest(q.Session, q.AgentKey)
	rest, _ := json.Marshal([]any{q.Title, q.Kind, q.Issue, q.Why, q.Options})
	q.Rev = digest(q.Key, string(rest))
	return q, cut, nil
}

// sweep removes what has run out: a pod's list that was not renewed, an answer that was never confirmed (it becomes
// failed, so its text is kept; a dismissal, which has none, goes), and a failed answer kept as long as an answer is.
func (s *Service) sweep(ctx context.Context, now time.Time) error {
	sources, err := s.st.sources(ctx)
	if err != nil {
		return err
	}
	gone := map[string]bool{}
	for _, src := range sources {
		if strings.HasPrefix(src.Name, KindPod+".") && now.Sub(src.LastSeen) > s.cfg.podList() {
			gone[src.Name] = true
			if err := s.st.delete(ctx, sourcePrefix+src.Name); err != nil {
				return err
			}
		}
	}
	answers, err := s.st.answers(ctx)
	if err != nil {
		return err
	}
	for _, a := range answers {
		switch {
		case a.State == StatePending && (gone[a.Source] || a.Dismiss && now.Sub(a.At) > s.cfg.answerLife()):
			err = s.st.delete(ctx, answerPrefix+a.ID) // a dismissal has no text to keep
		case a.State == StatePending && now.Sub(a.At) > s.cfg.answerLife():
			a.State, a.FailedAt, a.Reason = StateFailed, a.At.Add(s.cfg.answerLife()), "not collected in time"
			err = s.st.put(ctx, answerPrefix+a.ID, a)
			if err == nil && now.Sub(a.FailedAt) > s.cfg.answerLife() {
				err = s.st.delete(ctx, answerPrefix+a.ID)
			}
		case a.State == StateFailed && now.Sub(a.FailedAt) > s.cfg.answerLife():
			err = s.st.delete(ctx, answerPrefix+a.ID)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Put replaces the whole list of the source (named kind.name). An answer waiting for a question that has changed is
// failed, so it is never typed for a different question and its text is kept. One whose question is no longer there
// stays waiting: a delivered answer's question leaves the list before the source confirms it, so only the source can tell
// delivered from lost (it confirms a lost one as failed). A failed answer keeps its text.
func (s *Service) Put(ctx context.Context, name string, in PutIn) Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	reply := ok()
	var questions []Question
	index := map[string]int{}
	for _, q := range in.Questions {
		q, cut, err := s.prepare(q)
		if err != nil {
			return refuse("%v", err)
		}
		if cut {
			reply.Cut++
		}
		if i, dup := index[q.Key]; dup {
			questions[i] = q
			continue
		}
		index[q.Key] = len(questions)
		questions = append(questions, q)
	}
	if err := s.st.put(ctx, sourcePrefix+name, source{Name: name, LastSeen: now, Questions: questions}); err != nil {
		return refuse("could not keep the list: %v", err)
	}
	answers, err := s.st.answers(ctx)
	if err == nil {
		for _, a := range answers {
			if i, open := index[a.Key]; a.Source == name && a.State == StatePending && open && questions[i].Rev != a.Rev {
				a.State, a.FailedAt, a.Reason = StateFailed, now, "the question changed"
				err = errors.Join(err, s.st.put(ctx, answerPrefix+a.ID, a))
			}
		}
	}
	if err == nil {
		err = s.sweep(ctx, now)
	}
	if err != nil {
		return refuse("could not keep the list: %v", err)
	}
	return reply
}

// List is every source with its questions and their answers, the sources and questions in a steady order.
func (s *Service) List(ctx context.Context) Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return refuse("could not read the list: %v", err)
	}
	sources, err := s.st.sources(ctx)
	if err != nil {
		return refuse("could not read the list: %v", err)
	}
	answers, err := s.st.answers(ctx)
	if err != nil {
		return refuse("could not read the list: %v", err)
	}
	slices.SortFunc(sources, func(a, b source) int { return strings.Compare(a.Name, b.Name) })
	reply := ok()
	reply.Sources = []SourceView{}
	for _, src := range sources {
		view := SourceView{Source: src.Name, LastSeen: src.LastSeen, OutOfReach: now.Sub(src.LastSeen) > s.cfg.outOfReach(), Questions: []QuestionView{}}
		shown := map[string]bool{}
		for _, q := range src.Questions {
			qv := QuestionView{Question: q}
			for _, a := range answers {
				if a.Source == src.Name && a.Key == q.Key && a.Rev == q.Rev {
					qv.Answer = &a
					shown[a.ID] = true
					break
				}
			}
			view.Questions = append(view.Questions, qv)
		}
		for _, a := range answers {
			if a.Source == src.Name && a.State == StateFailed && !shown[a.ID] {
				view.Lost = append(view.Lost, a)
			}
		}
		reply.Sources = append(reply.Sources, view)
	}
	return reply
}

// Answer records the owner's answer to one open question. A question that has cleared or changed is refused, so an
// answer is never kept for the next one. The same answer again is the one already kept. A dismissal of a question
// whose source is out of reach also takes it off the list at once (VRL-1054).
func (s *Service) Answer(ctx context.Context, in AnswerIn) Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return refuse("could not keep the answer: %v", err)
	}
	switch {
	case in.Dismiss && in.Text != "":
		return refuse("a dismissal has no text")
	case !in.Dismiss && strings.TrimSpace(in.Text) == "":
		return refuse("the answer is empty")
	}
	kind, name, found := strings.Cut(in.Source, ".")
	if !found || !slices.Contains([]string{KindPC, KindPod}, kind) || !nameRe.MatchString(name) {
		return refuse("%q is not a source", in.Source)
	}
	src, found, err := s.st.source(ctx, in.Source)
	if err != nil {
		return refuse("could not keep the answer: %v", err)
	}
	key := digest(in.Session, in.AgentKey)
	var question *Question
	for i := range src.Questions {
		if found && src.Questions[i].Key == key {
			question = &src.Questions[i]
		}
	}
	switch {
	case question == nil:
		return refuse("the question %q is no longer open at %s", in.AgentKey, in.Source)
	case question.Rev != in.Rev:
		return refuse("the question %q has changed; read it again before answering", in.AgentKey)
	}
	answers, err := s.st.answers(ctx)
	if err != nil {
		return refuse("could not keep the answer: %v", err)
	}
	a := Answer{ID: digest(in.Source, question.Key, question.Rev, fmt.Sprint(in.Dismiss), in.Text), Source: in.Source, Key: question.Key, Session: question.Session,
		AgentKey: question.AgentKey, Title: question.Title, Rev: question.Rev, Text: in.Text, Dismiss: in.Dismiss, At: now, State: StatePending}
	for _, old := range answers {
		if old.Source != in.Source || old.Key != question.Key {
			continue
		}
		switch {
		case old.ID == a.ID && old.State == StatePending:
			r := ok()
			r.Answer, r.Duplicate = &old, true
			return r
		case old.State == StatePending:
			return refuse("an answer to %q is waiting to be delivered", in.AgentKey)
		}
		if err := s.st.delete(ctx, answerPrefix+old.ID); err != nil { // a failed one: this is the retry
			return refuse("could not keep the answer: %v", err)
		}
	}
	if err := s.st.put(ctx, answerPrefix+a.ID, a); err != nil {
		return refuse("could not keep the answer: %v", err)
	}
	if a.Dismiss && now.Sub(src.LastSeen) > s.cfg.outOfReach() {
		// Its session has ended or its source no longer reports (a gone pod, a computer that stopped): nothing would ever
		// clear the line, so the dismissal does at once. It still waits for the source, which clears the question
		// itself if it comes back with it.
		src.Questions = slices.DeleteFunc(src.Questions, func(q Question) bool { return q.Key == a.Key })
		if err := s.st.put(ctx, sourcePrefix+src.Name, src); err != nil {
			return refuse("could not keep the answer: %v", err)
		}
	}
	r := ok()
	r.Answer = &a
	return r
}

// Collect is the source's answers not yet confirmed as delivered, oldest first; it is also a sign that the source is there.
func (s *Service) Collect(ctx context.Context, name string) Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.sweep(ctx, now); err != nil {
		return refuse("could not read the answers: %v", err)
	}
	if err := s.touch(ctx, name, now); err != nil {
		return refuse("could not read the answers: %v", err)
	}
	answers, err := s.st.answers(ctx)
	if err != nil {
		return refuse("could not read the answers: %v", err)
	}
	reply := ok()
	reply.Answers = []Answer{}
	for _, a := range answers {
		if a.Source == name && a.State == StatePending {
			reply.Answers = append(reply.Answers, a)
		}
	}
	slices.SortFunc(reply.Answers, func(a, b Answer) int { return a.At.Compare(b.At) })
	return reply
}

// touch records that the source was heard from, if it has a list.
func (s *Service) touch(ctx context.Context, name string, now time.Time) error {
	src, found, err := s.st.source(ctx, name)
	if err != nil || !found {
		return err
	}
	src.LastSeen = now
	return s.st.put(ctx, sourcePrefix+name, src)
}

// Confirm settles one answer of the source: delivered, it is gone; not delivered, it is kept with its text for the
// answer's life. An answer already gone (confirmed twice) is no error: one delivery is one delivery.
func (s *Service) Confirm(ctx context.Context, name string, in ConfirmIn) Reply {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if err := s.touch(ctx, name, now); err != nil {
		return refuse("could not settle the answer: %v", err)
	}
	var a Answer
	found, err := s.st.get(ctx, answerPrefix+in.ID, &a)
	switch {
	case err != nil:
		return refuse("could not settle the answer: %v", err)
	case !found:
		return ok()
	case a.Source != name:
		return refuse("that answer is not %s's", name)
	case in.Delivered:
		err = s.st.delete(ctx, answerPrefix+a.ID)
	case a.State == StatePending:
		a.State, a.FailedAt, a.Reason = StateFailed, now, in.Reason
		err = s.st.put(ctx, answerPrefix+a.ID, a)
	}
	if err != nil {
		return refuse("could not settle the answer: %v", err)
	}
	return ok()
}

// versioned is a request that carries its protocol version.
type versioned interface{ version() int }

func (in PutIn) version() int     { return in.V }
func (in CollectIn) version() int { return in.V }
func (in ConfirmIn) version() int { return in.V }
func (in ListIn) version() int    { return in.V }
func (in AnswerIn) version() int  { return in.V }

// call decodes a request and hands it to f, unless it is of another protocol version (a request that is not JSON reads
// as version 0): nothing is done for it.
func call[T versioned](data []byte, f func(T) Reply) Reply {
	var in T
	_ = json.Unmarshal(data, &in)
	if v := in.version(); v != ProtocolVersion {
		return refuse("protocol version %d is not served; this is %d", v, ProtocolVersion)
	}
	return f(in)
}

// sourceOf is the source (kind.name) a subject needsyou.<kind>.<name>.<op> names.
func sourceOf(subject string) (name string, valid bool) {
	tokens := strings.Split(subject, ".")
	if len(tokens) != 4 || tokens[0] != "needsyou" || !slices.Contains([]string{KindPC, KindPod}, tokens[1]) || !nameRe.MatchString(tokens[2]) {
		return "", false
	}
	return tokens[1] + "." + tokens[2], true
}

func (s *Service) handle(ctx context.Context, subject string, data []byte) Reply {
	name, valid := sourceOf(subject)
	switch {
	case subject == SubjectList:
		return call(data, func(in ListIn) Reply { return s.List(ctx) })
	case subject == SubjectAnswer:
		return call(data, func(in AnswerIn) Reply { return s.Answer(ctx, in) })
	case !valid:
		return refuse("%q is not a needs-you subject", subject)
	}
	switch op := subject[strings.LastIndex(subject, ".")+1:]; op {
	case OpPut:
		return call(data, func(in PutIn) Reply { return s.Put(ctx, name, in) })
	case OpCollect:
		return call(data, func(in CollectIn) Reply { return s.Collect(ctx, name) })
	case OpConfirm:
		return call(data, func(in ConfirmIn) Reply { return s.Confirm(ctx, name, in) })
	default:
		return refuse("%q is not a needs-you operation", op)
	}
}

// Serve answers the service's subjects on nc until the returned stop is called.
func (s *Service) Serve(nc *nats.Conn) (stop func(), err error) {
	var (
		subs  []*nats.Subscription
		calls sync.WaitGroup
	)
	stop = func() {
		for _, sub := range subs {
			_ = sub.Unsubscribe()
		}
		calls.Wait()
	}
	for _, subject := range Services {
		sub, err := nc.Subscribe(subject, func(msg *nats.Msg) {
			calls.Add(1)
			go func() {
				defer calls.Done()
				ctx, cancel := context.WithTimeout(context.Background(), callTimeout)
				defer cancel()
				data, _ := json.Marshal(s.handle(ctx, msg.Subject, msg.Data))
				_ = msg.Respond(data)
			}()
		})
		if err != nil {
			stop()
			return nil, err
		}
		subs = append(subs, sub)
	}
	return stop, nc.Flush()
}
