package local

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Claim 8: the format is read in all its forms; a message without it that ends in a question is a plain line.
func TestTheFormatIsReadInAllItsForms(t *testing.T) {
	single, ok := ParseBlock("Some talk first.\n\n---\n**Needs you**\n\n**Question:** Keep the rules?\n**Key:** ABC-12-rules\n**Why:** They also let sessions upload.\n1. **Drop them (recommended):** the tab removes both.\n2. **Keep them:** PR #239 stays.\n\n---")
	want := Asked{Key: "ABC-12-rules", Title: "Keep the rules?", Why: "They also let sessions upload.", Options: []needsyou.Option{
		{Label: "Drop them", Detail: "the tab removes both.", Recommended: true}, {Label: "Keep them", Detail: "PR #239 stays."}}}
	if !ok || len(single.Questions) != 1 || !reflect.DeepEqual(single.Questions[0], want) {
		t.Errorf("one question: %+v", single)
	}
	// The issue is the key's start; a stale `**Issue:**` line is no field and changes nothing.
	old, _ := ParseBlock("**Needs you**\n\n**Question:** Keep?\n**Key:** ABC-12-rules\n**Issue:** ZZZ-9\n**Why:** because\n")
	if q := fromAsked(Terminal{}, Record{}, old.Questions[0], time.Time{}); q.Issue != "ABC-12" || q.Why != "because" {
		t.Errorf("the issue of a keyed question comes from its key: %+v", q)
	}
	several, _ := ParseBlock("---\n**Needs you**\n\n**Question A:** First?\n**Key:** ABC-1-first\n**Later:** after PR #242 lands\n1. **Yes:** a\n\n**Question B:** Second?\n**Why:** two lines\nof reason\n1. **No (recommended):** b\n**Settled:** old-key\n\n---")
	if len(several.Questions) != 2 || several.Questions[0].Later != "after PR #242 lands" || several.Questions[1].Why != "two lines of reason" ||
		!several.Questions[1].Options[0].Recommended || !reflect.DeepEqual(several.Settled, []string{"old-key"}) {
		t.Errorf("lettered, later and settled: %+v", several)
	}
	if _, ok := ParseBlock("The format is:\n```\n**Needs you**\n**Question:** Quoted?\n```\nThat is all."); ok {
		t.Error("a format quoted in a code fence was read as a question")
	}
	title, context, ok := PlainQuestion("I changed three files. Shall I also rename the helper?")
	if !ok || title != "Shall I also rename the helper?" || !strings.Contains(context, "three files") {
		t.Errorf("plain question: %q %q %v", title, context, ok)
	}
	if _, _, ok := PlainQuestion("Done. The tests pass."); ok {
		t.Error("a statement was read as a question")
	}
}

// Claim 1: an answer goes only to the session that asked, with two sessions in one folder; where the session is not
// certain the line reads "answer in its tab" and nothing is typed.
func TestAnAnswerGoesOnlyToTheSessionThatAsked(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.addClaude("t2", 102, "sess-b")
	r.claude.say("sess-a", format("Question for A?"))
	r.claude.say("sess-b", format("Question for B?"))
	r.run()
	r.bus.answer("a1", "sess-b", "Question for B?", "1")
	r.run()
	if !reflect.DeepEqual(r.hc.sent, []string{"t2: " + slug("Question for B?") + ": 1"}) {
		t.Errorf("typed %v; the answer is B's and goes to its terminal only", r.hc.sent)
	}

	// Two OpenCode terminals in one folder: the session cannot be told apart.
	oc := &fakeOpenCode{cwd: "/work"}
	oc.say(format("Which one?"))
	r.s.Readers = append(r.s.Readers, &OpenCode{Run: oc})
	r.hc.set(Terminal{Address: "t3", Agent: "opencode", Cwd: "/work"})
	r.hc.set(Terminal{Address: "t4", Agent: "opencode", Cwd: "/work"})
	m := r.run()
	var line needsyou.Question
	for _, q := range m.Sources[0].Questions {
		if q.Title == "Which one?" {
			line = q.Question
		}
	}
	if line.Kind != needsyou.KindGoToTab || !strings.Contains(line.Why, "Answer in its tab") || line.Where != "t3,t4" {
		t.Errorf("an uncertain session's line: %+v", line)
	}
	r.bus.answer("a2", "ses_1", "Which one?", "1")
	r.run()
	if len(r.hc.sent) != 1 || r.bus.confirmed["a2"] != "answer in its tab" {
		t.Errorf("sent %v, confirmed %v: nothing is typed where the session is not certain", r.hc.sent, r.bus.confirmed)
	}
}

// Claim 2: an answer is never typed into a permission prompt or a question box.
func TestNothingIsTypedIntoABlockedSession(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.claude.say("sess-a", format("Shall I?"))
	r.run()
	blocked := r.hc.terminals["t1"]
	blocked.Status, blocked.StatusKind, blocked.StatusMsg = "blocked", "permission", "approve Bash: touch made.txt"
	r.hc.set(blocked)
	m := r.run()
	if !strings.Contains(titlesOf(m), "Permission: approve Bash: touch made.txt") {
		t.Errorf("the permission prompt has no line: %s", titlesOf(m))
	}
	r.bus.answer("a1", "sess-a", "Shall I?", "1")
	r.run()
	if len(r.hc.sent) != 0 || !strings.Contains(r.bus.confirmed["a1"], "permission prompt") {
		t.Errorf("typed %v, confirmed %q: the answer would have answered the dialog", r.hc.sent, r.bus.confirmed["a1"])
	}

	// It became blocked between the list and the typing: the fresh status is read before typing.
	r2 := newRig(t)
	r2.addClaude("t1", 101, "sess-a")
	r2.claude.say("sess-a", format("Shall I?"))
	r2.run()
	r2.bus.answer("a1", "sess-a", "Shall I?", "1")
	m2, deliver, _ := r2.s.Sync(context.Background())
	_ = m2
	b := r2.hc.terminals["t1"]
	b.Status = "blocked"
	r2.hc.set(b)
	deliver(context.Background())
	if len(r2.hc.sent) != 0 {
		t.Errorf("typed %v into a session that had become blocked", r2.hc.sent)
	}

	// A question box that hc does not report as blocked is in the record (OpenCode): a line that only goes to the tab.
	for _, v2 := range []bool{false, true} {
		r3 := newRig(t)
		oc := &fakeOpenCode{cwd: "/work", v2: v2}
		oc.box("Pick a pet?")
		r3.s.Readers = []Reader{&OpenCode{Run: oc}}
		r3.hc.set(Terminal{Address: "t1", Agent: "opencode", Cwd: "/work"})
		m3 := r3.run()
		r3.bus.answerKey("a1", "ses_1", "Question box: Pick a pet?", "1")
		r3.run()
		if titlesOf(m3) != "Question box: Pick a pet?" || len(r3.hc.sent) != 0 || r3.bus.confirmed["a1"] != "answer in its tab" {
			t.Errorf("v2=%v question box: %q, typed %v, confirmed %q", v2, titlesOf(m3), r3.hc.sent, r3.bus.confirmed["a1"])
		}
	}
}

// Claim 3: a run that stops between typing and confirming, or between writing the intent and typing, or that overlaps
// another, never types twice.
func TestAnAnswerIsNeverTypedTwice(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.claude.say("sess-a", format("Shall I?"))
	r.hc.onSend = func(_, text string) { r.claude.prompt("sess-a", "human", "typed", text) }
	r.run()
	r.bus.answer("a1", "sess-a", "Shall I?", "1")
	r.bus.confirmErr = true // the run stops after typing: it cannot say so
	r.run()
	r.run()
	r.bus.confirmErr = false
	r.run()
	if len(r.hc.sent) != 1 || r.bus.confirmed["a1"] != "delivered" {
		t.Errorf("typed %v, confirmed %v: one typing, then confirmed", r.hc.sent, r.bus.confirmed)
	}

	// Stopped after the intent was written and before the typing: not typed, not guessed delivered.
	r2 := newRig(t)
	r2.addClaude("t1", 101, "sess-a")
	r2.claude.say("sess-a", format("Shall I?"))
	r2.run()
	a := r2.bus.answer("a1", "sess-a", "Shall I?", "1")
	if err := r2.s.Store.SaveDeliveries(Deliveries{Entries: []Delivery{{ID: "a1", AnswerAt: a.At, Terminal: "t1", Session: "sess-a",
		Key: slug("Shall I?"), Text: "1", Phase: PhaseTyping, IntentAt: r2.now}}}); err != nil {
		t.Fatal(err)
	}
	r2.run()
	if len(r2.hc.sent) != 0 || !strings.Contains(r2.bus.confirmed["a1"], "interrupted") {
		t.Errorf("typed %v, confirmed %q", r2.hc.sent, r2.bus.confirmed["a1"])
	}

	// Overlap: a run that finds the typing taken skips it; one that finds the list taken prints the last list.
	r3 := newRig(t)
	r3.addClaude("t1", 101, "sess-a")
	r3.claude.say("sess-a", format("Shall I?"))
	first := r3.run()
	r3.bus.answer("a1", "sess-a", "Shall I?", "1")
	typing, _, _ := r3.s.Store.TryLock("deliver.lock")
	r3.run()
	typing.Release()
	if len(r3.hc.sent) != 0 {
		t.Errorf("typed %v while another run was typing", r3.hc.sent)
	}
	listing, _, _ := r3.s.Store.TryLock("sync.lock")
	again, deliver, err := r3.s.Sync(context.Background())
	listing.Release()
	if err != nil || deliver != nil || titlesOf(again) != titlesOf(first) {
		t.Errorf("an overlapping run: %q %v %v; want the last list %q", titlesOf(again), deliver != nil, err, titlesOf(first))
	}
}

// Claim 4: a delivered answer clears its own question only, although the session records it as a typed prompt.
func TestADeliveredAnswerClearsItsOwnQuestionOnly(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.claude.say("sess-a", "---\n**Needs you**\n\n**Question A:** First?\n**Key:** first\n1. **Yes:** a\n\n**Question B:** Second?\n**Key:** second\n1. **No:** b\n\n---")
	r.hc.onSend = func(_, text string) { r.claude.prompt("sess-a", "human", "typed", text) }
	if got := titlesOf(r.run()); got != "First?|Second?" {
		t.Fatalf("asked: %s", got)
	}
	r.bus.answer("a1", "sess-a", "First?", "yes please")
	r.run() // typed
	got := titlesOf(r.run())
	if got != "Second?" || r.bus.confirmed["a1"] != "delivered" {
		t.Errorf("after the answer: %q, confirmed %v; only First? goes", got, r.bus.confirmed)
	}
	// A prompt the owner types in the tab clears nothing.
	r.claude.prompt("sess-a", "human", "typed", "go on")
	if got := titlesOf(r.run()); got != "Second?" {
		t.Errorf("the owner's own prompt left %q", got)
	}
}

// Claim 5: in each harness a question stays whatever the session records, an owner's prompt or the agent's next
// message, until the agent settles it by its key; a question nobody keyed lasts until the agent's next message.
func TestAKeyedQuestionStaysAcrossPromptsAndMessagesUntilSettled(t *testing.T) {
	for _, name := range []string{"claude-code", "opencode", "opencode 2.x", "pi"} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			var h harness
			for _, c := range r.harnesses() {
				if c.name == name {
					h = c
				}
			}
			if name != "claude-code" {
				r.s.Readers = nil
			}
			h.rig(r, "t1")
			h.say(format("Shall I?"))
			for kind, add := range h.notOwn {
				add()
				if got := titlesOf(r.run()); got != "Shall I?" {
					t.Errorf("%s: a prompt that is %s cleared the question: %q", name, kind, got)
				}
			}
			for kind, add := range h.owner {
				add()
				if got := titlesOf(r.run()); got != "Shall I?" {
					t.Errorf("%s: the owner's %s prompt left %q", name, kind, got)
				}
			}
			h.say("Working on something else.")
			h.say("Is it fine to go on?")
			if got := titlesOf(r.run()); got != "Is it fine to go on?|Shall I?" {
				t.Errorf("%s: after other messages: %q", name, got)
			}
			h.say("Done.\n\n**Settled:** " + slug("Shall I?"))
			if got := titlesOf(r.run()); got != "" {
				t.Errorf("%s: after Settled, with the plain line gone at the next message: %q", name, got)
			}
		})
	}
}

// A question box, dismissed or answered, ends its own line and nothing else: a tool result is not the owner's prompt, so
// the session's other questions stay.
func TestAClosedQuestionBoxEndsItsLineOnly(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-pm")
	pm := r.hc.terminals["t1"]
	r.claude.say("sess-pm", format("First?"))
	r.claude.box("sess-pm", "tool-1", "Which editor?")
	if got := titlesOf(r.run()); got != "First?|Question box: Which editor?" {
		t.Fatalf("with the box open: %q", got)
	}
	pm.Status, pm.StatusKind, pm.StatusMsg = "blocked", "question", "answer: Which editor? (vim / emacs)"
	r.hc.set(pm)
	if got := titlesOf(r.run()); got != "First?|Question box: Which editor?" {
		t.Errorf("with the terminal blocked too, the line keeps its title: %q", got)
	}
	pm.Status = "done"
	r.hc.set(pm)
	r.claude.result("sess-pm", "tool-1", true) // dismissed: a rejection, then the interrupted line
	r.claude.interrupted("sess-pm")
	if got := titlesOf(r.run()); got != "First?" {
		t.Errorf("after the box was dismissed: %q", got)
	}
	r.claude.box("sess-pm", "tool-2", "Which shell?")
	r.claude.result("sess-pm", "tool-2", false) // answered
	if got := titlesOf(r.run()); got != "First?" {
		t.Errorf("after the box was answered: %q", got)
	}
}

// Claim 6: a session record that cannot be read keeps its questions; a closed terminal loses them.
func TestAnUnreadableRecordKeepsItsQuestions(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.claude.say("sess-a", format("Shall I?"))
	r.run()
	write(t, r.claude.path("sess-a"), "this is not a record\n{broken")
	if got := titlesOf(r.run()); got != "Shall I?" {
		t.Errorf("a record that cannot be read: %q", got)
	}
	if puts := len(r.bus.puts); puts != 1 {
		t.Errorf("the list was sent %d times; an unreadable record must not change it", puts)
	}
	r.hc.mu.Lock()
	delete(r.hc.terminals, "t1")
	r.hc.mu.Unlock()
	if got := titlesOf(r.run()); got != "" {
		t.Errorf("a closed terminal's questions stay: %q", got)
	}
}

// Claim 8: an answer that cannot be delivered is confirmed as not delivered with the reason (the service keeps its text).
func TestAnUndeliveredAnswerIsSaidSo(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.claude.say("sess-a", format("Shall I?"))
	r.run()
	r.bus.answer("a1", "sess-a", "Shall I?", "1")
	r.hc.sendErr = ErrGone
	r.run()
	if r.bus.confirmed["a1"] != "the session is closed" {
		t.Errorf("confirmed %q", r.bus.confirmed["a1"])
	}
	r.bus.answer("a2", "sess-a", "Gone question?", "1")
	r.run()
	if !strings.Contains(r.bus.confirmed["a2"], "no longer open") {
		t.Errorf("an answer to a question that cleared: %q", r.bus.confirmed["a2"])
	}
}

// The list is sent when it changed, when the service lost it and after a refusal; with the service out of reach the
// last list comes back with its time.
func TestTheListIsSentWhenItChangedOrTheServiceLostIt(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.claude.say("sess-a", format("Shall I?"))
	r.run()
	r.run()
	if len(r.bus.puts) != 1 {
		t.Errorf("an unchanged list was sent %d times", len(r.bus.puts))
	}
	r.bus.list = nil // the service was remade empty
	if got := titlesOf(r.run()); got != "Shall I?" || len(r.bus.puts) != 2 {
		t.Errorf("a list the service lost: %q after %d puts", got, len(r.bus.puts))
	}
	r.claude.say("sess-a", format("Another?")+"\n**Settled:** shall-i")
	r.bus.refuse = true
	r.run()
	r.bus.refuse = false
	r.run()
	if len(r.bus.puts) != 3 || r.bus.puts[2][0].Title != "Another?" {
		t.Errorf("after a refused put the list is sent again: %d puts", len(r.bus.puts))
	}
	r.bus.down = true
	r.now = r.now.Add(time.Minute)
	m := r.run()
	if !m.Offline || titlesOf(m) != "Another?" || m.At.IsZero() {
		t.Errorf("out of reach: %+v", m)
	}
}

// fakeGH answers `gh pr list`.
type fakeGH struct {
	calls int
	prs   []map[string]any
}

func (g *fakeGH) Run(_ context.Context, name string, _ ...string) (Result, error) {
	g.calls++
	out, _ := json.Marshal(g.prs)
	return Result{Out: out}, nil
}

func pr(n int, title string, draft bool, head string, reviews ...map[string]any) map[string]any {
	return map[string]any{"number": n, "title": title, "url": fmt.Sprintf("https://github.com/o/r/pull/%d", n), "isDraft": draft, "headRefOid": head,
		"createdAt": t0.Format(time.RFC3339), "latestReviews": reviews}
}

func review(login, state, head string) map[string]any {
	return map[string]any{"author": map[string]any{"login": login}, "state": state, "commit": map[string]any{"oid": head}}
}

// Claim 7: a PR has one line, also when two computers send it or a manager asks about it; a draft, an approved PR and an
// answered one have none; GitHub is asked at most once a minute.
func TestAPullRequestHasOneLine(t *testing.T) {
	r := newRig(t)
	gh := &fakeGH{prs: []map[string]any{
		pr(1, "ABC-5 Waits", false, "h1"),
		pr(2, "Draft", true, "h2"),
		pr(3, "Approved", false, "h3", review("owner", "APPROVED", "h3")),
		pr(4, "Pushed after approval", false, "h5", review("owner", "APPROVED", "h4")),
		pr(5, "Approved by someone else", false, "h6", review("someone", "APPROVED", "h6")),
	}}
	r.s.Run, r.s.PRs = gh, PRs{Repositories: []string{"o/r"}, Owner: "owner"}
	r.hc.terminals = map[string]Terminal{}
	m := r.run()
	r.run()
	var got []string
	for _, q := range m.Sources[0].Questions {
		got = append(got, q.Title+" "+q.Issue)
	}
	if !reflect.DeepEqual(got, []string{"Approve PR #1 ABC-5", "Approve PR #4 ", "Approve PR #5 "}) || gh.calls != 1 {
		t.Errorf("lines %q after %d gh calls; a draft, an approved PR and a second look at GitHub are not lines", got, gh.calls)
	}
	r.now = r.now.Add(2 * time.Minute)
	r.run()
	if gh.calls != 2 {
		t.Errorf("gh was asked %d times; once a minute", gh.calls)
	}

	line := func(n int) needsyou.QuestionView {
		return needsyou.QuestionView{Question: needsyou.Question{Session: "gh:o/r", Title: fmt.Sprintf("Approve PR #%d", n), Kind: needsyou.KindPR,
			Where: fmt.Sprintf("https://github.com/o/r/pull/%d", n)}}
	}
	asked := needsyou.QuestionView{Question: needsyou.Question{Session: "pm", Title: "Approve PR #4 now?", Why: "A review is running.", Kind: needsyou.QuestionKind}}
	merged := MergeSources([]needsyou.SourceView{
		{Source: "pc.a", Questions: []needsyou.QuestionView{line(1), line(4)}},
		{Source: "pc.b", Questions: []needsyou.QuestionView{line(1), line(7), asked}},
	})
	var titles []string
	for _, s := range merged {
		for _, q := range s.Questions {
			titles = append(titles, s.Source+":"+q.Title)
		}
	}
	if !reflect.DeepEqual(titles, []string{"pc.a:Approve PR #1", "pc.b:Approve PR #7", "pc.b:Approve PR #4 now?"}) {
		t.Errorf("merged lines: %q", titles)
	}
}

// A message with the marker whose questions cannot be read is one line with the message as context; a block that reads
// is still its questions.
func TestAMarkedMessageThatCannotBeReadIsOneLine(t *testing.T) {
	unread := "Two things block the release.\n\n---\n**Needs you**\n\n**A. Where does the config live?**\n1. In the repo (recommended)\n2. In the home folder\n\n**B. Which port?**\n1. 8080\n2. 9090\n\nReply like A1 B1, or in your own words.\n\n---"
	readable := "---\n**Needs you**\n\n**Question:** Keep the rules?\n1. **Yes:** a\n\n---"
	rec := Record{Session: "s", Certain: true, Events: []Event{{Text: unread}}}
	open := Open(Terminal{Address: "t1"}, rec, nil, nil)
	if len(open) != 1 || open[0].Title != "A. Where does the config live?" || !strings.Contains(open[0].Why, "Reply like A1 B1") ||
		!strings.Contains(open[0].Why, "Two things block") || len(open[0].Options) != 0 {
		t.Errorf("unreadable marked message: %+v", open)
	}
	oneLine := Open(Terminal{Address: "t1"}, Record{Session: "s", Certain: true, Events: []Event{{Text: "**Needs you**\n**A. Which colour?** 1. Red 2. Blue"}}}, nil, nil)
	if len(oneLine) != 1 || oneLine[0].Title != "A. Which colour? 1. Red 2. Blue" {
		t.Errorf("a title is shown without its bold marks: %+v", oneLine)
	}
	open = Open(Terminal{Address: "t1"}, Record{Session: "s", Certain: true, Events: []Event{{Text: readable}}}, nil, nil)
	if len(open) != 1 || open[0].Title != "Keep the rules?" || len(open[0].Options) != 1 {
		t.Errorf("a block that reads: %+v", open)
	}
}

// Two open pull requests of one repository share a session, so each needs a key of its own: one key would make them one line
// at the service.
func TestTwoPullRequestsOfOneRepositoryHaveTwoKeys(t *testing.T) {
	r := newRig(t)
	r.s.Run = &fakeGH{prs: []map[string]any{pr(1, "One", false, "h1"), pr(2, "Two", false, "h2")}}
	r.s.PRs = PRs{Repositories: []string{"o/r"}, Owner: "owner"}
	r.hc.terminals = map[string]Terminal{}
	var keys []string
	for _, q := range r.run().Sources[0].Questions {
		keys = append(keys, q.Session+" "+q.AgentKey)
	}
	if !reflect.DeepEqual(keys, []string{"gh:o/r PR-1", "gh:o/r PR-2"}) {
		t.Errorf("lines %q: each PR is its own key", keys)
	}
}
