package local

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// resendEvery is how long a list that has not changed is trusted to be at the service: after it the list is sent again,
// which also fills a service that was remade empty (a computer reads the service's copy and does not wait for it).
const resendEvery = 5 * time.Minute

// Bus is what the service gives a source (needsyou.Client is one).
type Bus interface {
	Put(ctx context.Context, questions []needsyou.Question) (needsyou.Reply, error)
	Collect(ctx context.Context) ([]needsyou.Answer, error)
	Confirm(ctx context.Context, id string, delivered bool, reason string) error
	List(ctx context.Context) ([]needsyou.SourceView, error)
}

// Syncer is one computer's (or pod's) side of needs-you.
type Syncer struct {
	Source          string // pc.<computer> or pod.<id>
	Store           Store
	Bus             Bus
	HC              HC
	Readers         []Reader
	Run             Runner // for gh
	PRs             PRs
	PersistentLabel string   // k=v: a terminal with this label keeps its questions until they are settled
	Only            []string // terminal addresses or names; none means every terminal
	Now             func() time.Time
	Log             *slog.Logger
}

func (s *Syncer) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Syncer) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.New(slog.DiscardHandler)
}

// snapshot is what one list phase saw, for the delivery phase to use.
type snapshot struct {
	terminals map[string]Terminal
	records   map[string]Record // by terminal address
	questions []needsyou.Question
}

// Sync is one run: under the lock, read the sessions, send the list if it changed or the service lost it, print (return)
// the merged list, then type in the waiting answers. A run that finds another one working returns the last list.
// Typing waits for the owner's unfinished draft (up to a minute), so it comes last and has its own lock: a run that finds
// it taken still does the list and leaves the typing to it. background runs the typing in the caller's time: Sync
// returns the merged list and the function that types.
func (s *Syncer) Sync(ctx context.Context) (Merged, func(context.Context), error) {
	lock, held, err := s.Store.TryLock("sync.lock")
	if err != nil {
		return Merged{}, nil, err
	}
	if held {
		l, err := s.Store.Listed()
		return l.Merged, nil, err
	}
	defer lock.Release()
	merged, snap, err := s.listPhase(ctx)
	if err != nil {
		return merged, nil, err
	}
	return merged, func(ctx context.Context) { s.deliverPhase(ctx, snap) }, nil
}

func (s *Syncer) readerFor(agent string) Reader {
	for _, r := range s.Readers {
		if r.Agent() == agent {
			return r
		}
	}
	return nil
}

func (s *Syncer) agents() []string {
	var out []string
	for _, r := range s.Readers {
		out = append(out, r.Agent())
	}
	return out
}

func (s *Syncer) inScope(t Terminal) bool {
	return len(s.Only) == 0 || slices.Contains(s.Only, t.Address) || (t.Name != "" && slices.Contains(s.Only, t.Name))
}

func (s *Syncer) persistent(t Terminal) bool {
	k, v, ok := strings.Cut(s.PersistentLabel, "=")
	return ok && t.Labels[k] == v
}

func (s *Syncer) listPhase(ctx context.Context) (Merged, snapshot, error) {
	listed, err := s.Store.Listed()
	if err != nil {
		return Merged{}, snapshot{}, err
	}
	deliveries, err := s.Store.Deliveries()
	if err != nil {
		return Merged{}, snapshot{}, err
	}
	snap := snapshot{terminals: map[string]Terminal{}, records: map[string]Record{}}
	all, err := s.HC.Terminals(ctx, s.agents())
	var questions []needsyou.Question
	if err != nil {
		s.log().Warn("hc did not answer; the last list is kept", "err", err)
		questions = listed.Questions
	} else {
		questions = s.work(ctx, all, listed.Questions, deliveries.Entries, &snap)
	}
	lines, err := s.pullRequests(ctx, &listed)
	if err != nil {
		s.log().Warn("the pull requests could not be read; the last ones are kept", "err", err)
	}
	questions = append(questions, lines...)
	questions = tidy(questions)
	snap.questions = questions
	merged := s.send(ctx, &listed, questions)
	listed.Questions, listed.Merged = questions, merged
	if err := s.Store.SaveListed(listed); err != nil {
		return merged, snap, err
	}
	return merged, snap, nil
}

// work reads each terminal in scope and works out its questions. A session whose record cannot be read keeps the
// questions it had in the last list; a terminal that has ended loses them.
func (s *Syncer) work(ctx context.Context, all []Terminal, prev []needsyou.Question, deliveries []Delivery, snap *snapshot) []needsyou.Question {
	var out []needsyou.Question
	for _, t := range all {
		snap.terminals[t.Address] = t
		if !s.inScope(t) {
			// Not ours to read: its questions stay as they were.
			out = append(out, slices.DeleteFunc(slices.Clone(prev), func(q needsyou.Question) bool { return !at(q.Where, t.Address) })...)
			continue
		}
		reader := s.readerFor(t.Agent)
		rec, err := reader.Read(ctx, t, all, s.persistent(t))
		if err != nil {
			if t.Blocked() {
				out = append(out, Blocked(t))
			}
			s.log().Warn("a session record could not be read; its questions are kept", "terminal", t.Address, "err", err)
			out = append(out, slices.DeleteFunc(slices.Clone(prev), func(q needsyou.Question) bool {
				return !at(q.Where, t.Address) || strings.HasPrefix(q.Session, blockedPrefix)
			})...)
			continue
		}
		snap.records[t.Address] = rec
		open := Open(t, rec, s.persistent(t), deliveries)
		if t.Blocked() && !slices.ContainsFunc(open, func(q needsyou.Question) bool { return strings.HasPrefix(q.Title, boxPrefix) }) {
			out = append(out, Blocked(t))
		}
		for _, q := range open {
			if !rec.Certain {
				q.Where = candidates(t, all)
			}
			out = append(out, q)
		}
	}
	return out
}

// candidates is where an uncertain session may be: every terminal of the same program in the same folder, comma-joined.
func candidates(t Terminal, all []Terminal) string {
	var out []string
	for _, p := range all {
		if p.Agent == t.Agent && sameDir(p.Cwd, t.Cwd) {
			out = append(out, p.Address)
		}
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

// at says terminal is one of the places where names.
func at(where, terminal string) bool { return slices.Contains(strings.Split(where, ","), terminal) }

// tidy drops repeats of one question (one session and title) and puts the list in a steady order.
func tidy(qs []needsyou.Question) []needsyou.Question {
	seen := map[string]bool{}
	var out []needsyou.Question
	for _, q := range qs {
		if k := q.Session + "\x00" + q.Title; !seen[k] {
			seen[k] = true
			out = append(out, q)
		}
	}
	slices.SortStableFunc(out, func(a, b needsyou.Question) int {
		return strings.Compare(a.Where+a.Session+a.Title, b.Where+b.Session+b.Title)
	})
	return out
}

func (s *Syncer) pullRequests(ctx context.Context, listed *Listed) ([]needsyou.Question, error) {
	if len(s.PRs.Repositories) == 0 {
		return nil, nil
	}
	if now := s.now(); now.Sub(listed.PRs.At) < prEvery {
		return listed.PRs.Lines, nil
	}
	lines, err := prLines(ctx, s.Run, s.PRs)
	if err != nil { // asked again in a minute, not at every run
		listed.PRs.At = s.now()
		return listed.PRs.Lines, err
	}
	listed.PRs = PRCache{At: s.now(), Lines: lines}
	return lines, nil
}

func signature(qs []needsyou.Question) string {
	data, _ := json.Marshal(qs)
	h := sha256.Sum256(data)
	return hex.EncodeToString(h[:])
}

// send puts the list when it changed, when it has not been sent for resendEvery, or when the service's copy lacks it;
// then it reads the merged list. A put the service refuses whole keeps the service's old list: it is logged and the run
// goes on. With the service out of reach it returns the last merged list, marked.
func (s *Syncer) send(ctx context.Context, listed *Listed, questions []needsyou.Question) Merged {
	sig := signature(questions)
	put := func() {
		reply, err := s.Bus.Put(ctx, questions)
		switch {
		case err == nil:
			listed.Signature, listed.SentAt = sig, s.now()
		case reply.Error != "":
			s.log().Warn("the service refused the list; its old list stays", "err", err)
		default:
			s.log().Warn("the service could not be reached", "err", err)
		}
	}
	if sig != listed.Signature || s.now().Sub(listed.SentAt) >= resendEvery {
		put()
	}
	kind, _, _ := strings.Cut(s.Source, ".")
	if kind != needsyou.KindPC {
		return Merged{At: s.now(), Sources: []needsyou.SourceView{ownView(s.Source, questions, s.now())}} // a pod may not read the list
	}
	sources, err := s.Bus.List(ctx)
	if err != nil {
		return offline(listed.Merged, err)
	}
	if !holds(sources, s.Source, questions) && listed.Signature == sig {
		put() // the service lost it
		if sources, err = s.Bus.List(ctx); err != nil {
			return offline(listed.Merged, err)
		}
	}
	return Merged{At: s.now(), Sources: MergeSources(sources)}
}

func ownView(source string, qs []needsyou.Question, now time.Time) needsyou.SourceView {
	v := needsyou.SourceView{Source: source, LastSeen: now, Questions: []needsyou.QuestionView{}}
	for _, q := range qs {
		v.Questions = append(v.Questions, needsyou.QuestionView{Question: q})
	}
	return v
}

func offline(last Merged, err error) Merged {
	last.Offline, last.Error = true, err.Error()
	return last
}

// holds says the service's list of source has the same questions (session and title) as ours.
func holds(sources []needsyou.SourceView, source string, ours []needsyou.Question) bool {
	var theirs []string
	for _, v := range sources {
		if v.Source == source {
			for _, q := range v.Questions {
				theirs = append(theirs, q.Session+"\x00"+q.Title)
			}
		}
	}
	var mine []string
	for _, q := range ours {
		mine = append(mine, q.Session+"\x00"+q.Title)
	}
	slices.Sort(theirs)
	slices.Sort(mine)
	return slices.Equal(theirs, mine)
}

func reason(err error) string {
	switch {
	case errors.Is(err, ErrBlocked):
		return "the session waits on a permission prompt or a question box; answer in its tab"
	case errors.Is(err, ErrGone):
		return "the session is closed"
	}
	return fmt.Sprint(err)
}
