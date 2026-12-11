package needsyou_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Claim 1: a list belongs to the source named by the subject it was sent on, never by what its body says; two of the
// owner's computers on one login keep separate lists and each collects only its own answers.
func TestTwoComputersOnOneLoginKeepTheirOwnListsAndAnswers(t *testing.T) {
	r := newRig(t)
	laptop, desktop := r.computer("laptop"), r.computer("desktop")
	if _, err := laptop.Put(ctx(t), []needsyou.Question{question("s1", "Keep the rules?", "why"), question("s1", "Second?", "")}); err != nil {
		t.Fatal(err)
	}
	if _, err := desktop.Put(ctx(t), []needsyou.Question{question("s9", "Desktop only?", "")}); err != nil {
		t.Fatal(err)
	}
	// A body that names another source is not believed: the list lands under the subject's source.
	forged := `{"v":2,"source":"pod.run-1","name":"desktop","questions":[{"session":"s2","agent_key":"forged","title":"Forged","group":"now","kind":"question"}]}`
	msg, err := r.owner.Request(needsyou.Subject("pc", "laptop", needsyou.OpPut), []byte(forged), 5*time.Second)
	if err != nil || !strings.Contains(string(msg.Data), `"ok":true`) {
		t.Fatalf("put: %s %v", msg.Data, err)
	}
	sources, err := r.ownerClient().List(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(sources) != 2 || titles(find(t, sources, "pc.laptop")) != "Forged" || titles(find(t, sources, "pc.desktop")) != "Desktop only?" {
		t.Fatalf("lists: %+v", sources)
	}
	if _, err := r.answerTo("pc.desktop", "Desktop only?", "yes"); err != nil {
		t.Fatal(err)
	}
	if got, err := laptop.Collect(ctx(t)); err != nil || len(got) != 0 {
		t.Errorf("the laptop collected the desktop's answer: %+v %v", got, err)
	}
	if got, err := desktop.Collect(ctx(t)); err != nil || len(got) != 1 || got[0].Text != "yes" || got[0].Title != "Desktop only?" {
		t.Errorf("the desktop's answers: %+v %v", got, err)
	}
}

// Claim 2: one answer, sent twice or confirmed twice, is one delivery; a second, different answer to a question whose
// answer waits is refused, not queued behind it.
func TestAnAnswerSentOrConfirmedTwiceIsOneDelivery(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	if _, err := pc.Put(ctx(t), []needsyou.Question{question("s1", "Keep the rules?", "why")}); err != nil {
		t.Fatal(err)
	}
	first, err := r.answerTo("pc.laptop", "Keep the rules?", "1")
	if err != nil || first.Duplicate {
		t.Fatalf("first answer: %+v %v", first, err)
	}
	again, err := r.answerTo("pc.laptop", "Keep the rules?", "1")
	if err != nil || !again.Duplicate || again.Answer.ID != first.Answer.ID {
		t.Fatalf("the same answer again: %+v %v", again, err)
	}
	if _, err := r.answerTo("pc.laptop", "Keep the rules?", "2"); err == nil || !strings.Contains(err.Error(), "waiting to be delivered") {
		t.Errorf("a different answer while one waits: %v", err)
	}
	got, err := pc.Collect(ctx(t))
	if err != nil || len(got) != 1 {
		t.Fatalf("collected: %+v %v", got, err)
	}
	for i := 0; i < 2; i++ {
		if err := pc.Confirm(ctx(t), got[0].ID, true, ""); err != nil {
			t.Fatalf("confirm %d: %v", i, err)
		}
	}
	if left, err := pc.Collect(ctx(t)); err != nil || len(left) != 0 {
		t.Errorf("after delivery: %+v %v", left, err)
	}
}

// Claim 3: an answer to a question that has cleared or changed is refused, and one waiting for a question that then
// changes is never collected, so it is never taken for the next one's.
func TestAnAnswerToAClearedOrChangedQuestionIsRefused(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	old := question("s1", "Keep the rules?", "why")
	if _, err := pc.Put(ctx(t), []needsyou.Question{old, question("s1", "Other?", "")}); err != nil {
		t.Fatal(err)
	}
	sources, _ := r.ownerClient().List(ctx(t))
	stale := find(t, sources, "pc.laptop").Questions[0]
	if _, err := r.answerTo("pc.laptop", "Other?", "yes"); err != nil {
		t.Fatal(err)
	}

	changed := question("s1", "Keep the rules?", "a different why")
	if _, err := pc.Put(ctx(t), []needsyou.Question{changed}); err != nil { // "Other?" cleared, the first one changed
		t.Fatal(err)
	}
	answer := needsyou.AnswerIn{Source: "pc.laptop", Session: "s1", AgentKey: "Keep the rules?", Rev: stale.Rev, Text: "1"}
	if _, err := r.ownerClient().Answer(ctx(t), answer); err == nil || !strings.Contains(err.Error(), "changed") {
		t.Errorf("an answer to the question as it was: %v", err)
	}
	answer.AgentKey, answer.Rev = "Other?", ""
	if _, err := r.ownerClient().Answer(ctx(t), answer); err == nil || !strings.Contains(err.Error(), "no longer open") {
		t.Errorf("an answer to a cleared question: %v", err)
	}
	if got, err := pc.Collect(ctx(t)); err != nil || len(got) != 1 || got[0].Title != "Other?" { // waits for its source to settle it
		t.Errorf("the answer for a question that cleared: %+v %v", got, err)
	}
	if _, err := r.answerTo("pc.laptop", "Keep the rules?", "1"); err != nil { // waits ...
		t.Fatal(err)
	}
	changed.Why = "changed again"
	pc.Put(ctx(t), []needsyou.Question{changed}) // ... and the question changes under it
	if got, _ := pc.Collect(ctx(t)); len(got) != 1 || got[0].Title != "Other?" {
		t.Errorf("an answer was collected for a changed question: %+v", got)
	}
}

// An answer whose question has left the list is neither dropped nor shown until its source settles it: delivered, it
// leaves no trace; not delivered, it shows as lost with its text. For a question that came back changed it is failed
// at once, never collected.
func TestAnAnswerWhoseQuestionWentKeepsItsText(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	if _, err := pc.Put(ctx(t), []needsyou.Question{question("s1", "Closed?", ""), question("s1", "Typed?", ""), question("s1", "Changed?", "why")}); err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"Closed?", "Typed?", "Changed?"} {
		if _, err := r.answerTo("pc.laptop", title, "my words for "+title); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := pc.Put(ctx(t), []needsyou.Question{question("s1", "Changed?", "another why")}); err != nil {
		t.Fatal(err)
	}
	lost := func() []needsyou.Answer {
		sources, _ := r.ownerClient().List(ctx(t))
		return find(t, sources, "pc.laptop").Lost
	}
	if got := lost(); len(got) != 1 || got[0].Title != "Changed?" || got[0].Reason != "the question changed" || got[0].Text != "my words for Changed?" {
		t.Fatalf("lost before the source has said anything: %+v", got)
	}
	waiting, err := pc.Collect(ctx(t))
	if err != nil || len(waiting) != 2 {
		t.Fatalf("answers waiting for their source: %+v %v", waiting, err)
	}
	for _, a := range waiting {
		if err := pc.Confirm(ctx(t), a.ID, a.Title == "Typed?", "the question is no longer open in its session"); err != nil {
			t.Fatal(err)
		}
	}
	if got := lost(); len(got) != 2 || got[0].Title == "Typed?" || got[1].Title == "Typed?" {
		t.Errorf("lost after one was typed and one was not: %+v", got)
	}
}

// Claim 4: a silent source's questions stay listed (marked out of reach), a pod's list goes after its hours, and a list,
// an answer and its delivery go round across a restart of the service.
func TestASilentOrRestartedSourceStaysListedAndAnAnswerSurvivesARestart(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	if _, err := pc.Put(ctx(t), []needsyou.Question{question("s1", "Keep the rules?", "why")}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.answerTo("pc.laptop", "Keep the rules?", "1"); err != nil {
		t.Fatal(err)
	}
	r.restart()
	r.clock.Advance(10 * time.Minute)
	sources, err := r.ownerClient().List(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	laptop := find(t, sources, "pc.laptop")
	if !laptop.OutOfReach || titles(laptop) != "Keep the rules?" || laptop.Questions[0].Answer == nil {
		t.Fatalf("after a restart and ten silent minutes: %+v", laptop)
	}
	got, err := pc.Collect(ctx(t))
	if err != nil || len(got) != 1 || got[0].Text != "1" {
		t.Fatalf("collect after the restart: %+v %v", got, err)
	}
	if err := pc.Confirm(ctx(t), got[0].ID, true, ""); err != nil {
		t.Fatal(err)
	}
	sources, _ = r.ownerClient().List(ctx(t))
	if l := find(t, sources, "pc.laptop"); l.OutOfReach || l.Questions[0].Answer != nil {
		t.Errorf("after delivery: %+v", l)
	}
	r.clock.Advance(40 * time.Hour) // a computer's list stays until it sends another
	sources, _ = r.ownerClient().List(ctx(t))
	if l := find(t, sources, "pc.laptop"); titles(l) != "Keep the rules?" || !l.OutOfReach {
		t.Errorf("a computer's list after 40 hours: %+v", l)
	}
}

// Claim 4 (pods) and the answer's life: a pod's list goes 12 hours after it was last heard from; an answer that was
// never collected is given up after 12 hours and its text kept 12 more; one the source could not deliver keeps its
// text 12 hours, shown as failed.
func TestAPodListGoesAfter12HoursAndAnUndeliveredAnswerKeepsItsTextFor12(t *testing.T) {
	r := newRig(t)
	if reply := r.svc.Put(ctx(t), "pod.run-1", needsyou.PutIn{V: needsyou.ProtocolVersion, Questions: []needsyou.Question{question("s1", "Keep the rules?", "why")}}); !reply.OK {
		t.Fatal(reply.Error)
	}
	if _, err := r.computer("laptop").Put(ctx(t), []needsyou.Question{question("s1", "Keep the rules?", "why")}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.answerTo("pc.laptop", "Keep the rules?", "1"); err != nil {
		t.Fatal(err)
	}
	pc := r.computer("laptop")
	got, _ := pc.Collect(ctx(t))
	if err := pc.Confirm(ctx(t), got[0].ID, false, "the session is closed"); err != nil {
		t.Fatal(err)
	}
	listed := func() needsyou.SourceView {
		sources, err := r.ownerClient().List(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		return find(t, sources, "pc.laptop")
	}
	if a := listed().Questions[0].Answer; a == nil || a.State != needsyou.StateFailed || a.Text != "1" || a.Reason != "the session is closed" {
		t.Fatalf("a failed answer: %+v", a)
	}
	if again, _ := pc.Collect(ctx(t)); len(again) != 0 {
		t.Errorf("a failed answer was collected again: %+v", again)
	}
	r.clock.Advance(11 * time.Hour)
	sources, _ := r.ownerClient().List(ctx(t))
	find(t, sources, "pod.run-1")
	r.clock.Advance(2 * time.Hour)
	sources, _ = r.ownerClient().List(ctx(t))
	for _, s := range sources {
		if s.Source == "pod.run-1" {
			t.Errorf("a pod's list is still there 13 hours on: %+v", s)
		}
	}
	if a := listed().Questions[0].Answer; a != nil {
		t.Errorf("a failed answer is kept past 12 hours: %+v", a)
	}
}

// A too long context is cut and the question is kept; a question that cannot be listed (no group) refuses the whole
// list and leaves the last one in place.
func TestATooLongContextIsCutAndTheQuestionKept(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	long := question("s1", strings.Repeat("T", 500), strings.Repeat("why ", 500))
	long.Options[0].Detail = strings.Repeat("d", 5000)
	reply, err := pc.Put(ctx(t), []needsyou.Question{long})
	if err != nil || reply.Cut != 1 {
		t.Fatalf("put: %+v %v", reply, err)
	}
	sources, _ := r.ownerClient().List(ctx(t))
	q := find(t, sources, "pc.laptop").Questions
	if len(q) != 1 || len([]rune(q[0].Why)) != 50 || !strings.HasSuffix(q[0].Why, "...") || len([]rune(q[0].Options[0].Detail)) != 50 ||
		len([]rune(q[0].Title)) != 200 || q[0].Options[1].Label != "Keep them" {
		t.Fatalf("the cut question: %+v", q)
	}
	bad := question("s1", "No group", "")
	bad.Group = ""
	if _, err := pc.Put(ctx(t), []needsyou.Question{question("s1", "Replacement", ""), bad}); err == nil {
		t.Error("a question with no group was accepted")
	}
	sources, _ = r.ownerClient().List(ctx(t))
	if got := titles(find(t, sources, "pc.laptop")); got != strings.Repeat("T", 197)+"..." {
		t.Errorf("the refused list replaced the last one: %q", got)
	}
}

// Claim 1: a key two sessions use stays two questions, and an answer reaches only the session it names.
func TestTwoSessionsWithOneKeyAreTwoQuestionsAndAnAnswerReachesOnlyItsSession(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	a, b := question("sess-a", "Keep it?", "why"), question("sess-b", "Keep it?", "why")
	a.AgentKey, b.AgentKey = "VRL-1-keep", "VRL-1-keep"
	if _, err := pc.Put(ctx(t), []needsyou.Question{a, b}); err != nil {
		t.Fatal(err)
	}
	sources, _ := r.ownerClient().List(ctx(t))
	asked := find(t, sources, "pc.laptop").Questions
	if len(asked) != 2 || asked[0].Key == asked[1].Key {
		t.Fatalf("two sessions, one key: %+v", asked)
	}
	if _, err := r.ownerClient().Answer(ctx(t), needsyou.AnswerIn{Source: "pc.laptop", Session: "sess-b", AgentKey: "VRL-1-keep", Rev: asked[1].Rev, Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := pc.Collect(ctx(t)); len(got) != 1 || got[0].Session != "sess-b" || got[0].AgentKey != "VRL-1-keep" {
		t.Errorf("the answer: %+v", got)
	}
}

// Done when: a reworded title under one key is the same line with a new revision, and an answer sent before the
// reword is never collected, so never typed.
func TestARewordedQuestionKeepsItsLineButNotAnOlderAnswer(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	q := question("s1", "Keep it?", "why")
	q.AgentKey = "VRL-1-keep"
	if _, err := pc.Put(ctx(t), []needsyou.Question{q}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.answerTo("pc.laptop", "Keep it?", "yes"); err != nil {
		t.Fatal(err)
	}
	before, _ := r.ownerClient().List(ctx(t))
	q.Title = "Keep it for now?"
	if _, err := pc.Put(ctx(t), []needsyou.Question{q}); err != nil {
		t.Fatal(err)
	}
	after, _ := r.ownerClient().List(ctx(t))
	was, now := find(t, before, "pc.laptop").Questions, find(t, after, "pc.laptop").Questions
	if len(now) != 1 || now[0].Key != was[0].Key || now[0].Rev == was[0].Rev {
		t.Errorf("a reworded question: key %v, revision %v", now[0].Key == was[0].Key, now[0].Rev != was[0].Rev)
	}
	if got, _ := pc.Collect(ctx(t)); len(got) != 0 {
		t.Errorf("an answer to the old wording was collected: %+v", got)
	}
}

// Claim 10: a dismissal is an answer with no text and no typing; an empty answer that is not a dismissal, and a
// dismissal with text, are refused.
func TestADismissalIsAnAnswerWithNoText(t *testing.T) {
	r := newRig(t)
	pc := r.computer("laptop")
	if _, err := pc.Put(ctx(t), []needsyou.Question{question("s1", "Keep it?", "why")}); err != nil {
		t.Fatal(err)
	}
	sources, _ := r.ownerClient().List(ctx(t))
	rev := find(t, sources, "pc.laptop").Questions[0].Rev
	in := needsyou.AnswerIn{Source: "pc.laptop", Session: "s1", AgentKey: "Keep it?", Rev: rev}
	if _, err := r.ownerClient().Answer(ctx(t), in); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Errorf("an empty answer that is not a dismissal: %v", err)
	}
	withText := in
	withText.Dismiss, withText.Text = true, "no thanks"
	if _, err := r.ownerClient().Answer(ctx(t), withText); err == nil {
		t.Error("a dismissal with text was taken")
	}
	in.Dismiss = true
	if _, err := r.ownerClient().Answer(ctx(t), in); err != nil {
		t.Fatal(err)
	}
	if got, _ := pc.Collect(ctx(t)); len(got) != 1 || !got[0].Dismiss || got[0].Text != "" {
		t.Errorf("the dismissal as its source collects it: %+v", got)
	}
}

// A request of protocol version 1 (the last one) is refused and changes nothing.
func TestARequestOfAnotherProtocolVersionIsRefused(t *testing.T) {
	r := newRig(t)
	old := `{"v":1,"questions":[{"session":"s1","agent_key":"k","title":"Old?","group":"now","kind":"question"}]}`
	msg, err := r.owner.Request(needsyou.Subject("pc", "laptop", needsyou.OpPut), []byte(old), 5*time.Second)
	if err != nil || !strings.Contains(string(msg.Data), `"ok":false`) || !strings.Contains(string(msg.Data), "protocol version 1") {
		t.Fatalf("a version-1 put: %s %v", msg.Data, err)
	}
	if sources, _ := r.ownerClient().List(ctx(t)); len(sources) != 0 {
		t.Errorf("the refused request left a list: %+v", sources)
	}
}

// Two pull-request lines of one repository (one session, a key each) are two lines with two keys at the service.
func TestTwoPullRequestLinesOfOneRepositoryAreTwoLines(t *testing.T) {
	r := newRig(t)
	line := func(n int) needsyou.Question {
		return needsyou.Question{Session: "gh:o/r", AgentKey: fmt.Sprintf("PR-%d", n), Title: fmt.Sprintf("Approve PR #%d", n), Group: needsyou.GroupNow, Kind: needsyou.KindPR}
	}
	if _, err := r.computer("laptop").Put(ctx(t), []needsyou.Question{line(1), line(2)}); err != nil {
		t.Fatal(err)
	}
	sources, _ := r.ownerClient().List(ctx(t))
	got := find(t, sources, "pc.laptop").Questions
	if len(got) != 2 || got[0].Key == got[1].Key {
		t.Errorf("two PRs: %+v", got)
	}
}

// A question whose source no longer reports (a gone pod, a computer that stopped, so its sessions have ended) goes on
// a dismissal at once, and only on one: an answer with text, or time, clears nothing. A source still in reach clears
// its own question. A dismissal never collected goes without a "not delivered" note (VRL-1054).
func TestADismissalClearsTheQuestionOfASourceThatNoLongerReports(t *testing.T) {
	r := newRig(t)
	old, live := r.computer("old"), r.computer("live")
	if _, err := old.Put(ctx(t), []needsyou.Question{question("s1", "Keep it?", "why"), question("s1", "Drop it?", "why")}); err != nil {
		t.Fatal(err)
	}
	if reply := r.svc.Put(ctx(t), "pod.run-1", needsyou.PutIn{V: needsyou.ProtocolVersion, Questions: []needsyou.Question{question("s1", "Keep it?", "why")}}); !reply.OK {
		t.Fatal(reply.Error)
	}
	r.clock.Advance(10 * time.Minute)
	if _, err := live.Put(ctx(t), []needsyou.Question{question("s1", "Keep it?", "why")}); err != nil {
		t.Fatal(err)
	}
	dismiss := func(source, title string) {
		t.Helper()
		sources, _ := r.ownerClient().List(ctx(t))
		for _, q := range find(t, sources, source).Questions {
			if q.Title == title {
				if _, err := r.ownerClient().Answer(ctx(t), needsyou.AnswerIn{Source: source, Session: q.Session, AgentKey: q.AgentKey, Rev: q.Rev, Dismiss: true}); err != nil {
					t.Fatal(err)
				}
				return
			}
		}
		t.Fatalf("%s has no open question %q", source, title)
	}
	listed := func(source string) needsyou.SourceView {
		t.Helper()
		sources, err := r.ownerClient().List(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		return find(t, sources, source)
	}
	dismiss("pc.old", "Keep it?")
	if _, err := r.answerTo("pc.old", "Drop it?", "1"); err != nil {
		t.Fatal(err)
	}
	dismiss("pod.run-1", "Keep it?")
	dismiss("pc.live", "Keep it?")
	if got := titles(listed("pc.old")); got != "Drop it?" {
		t.Errorf("the out-of-reach computer after a dismissal and an answer: %q", got)
	}
	if got := titles(listed("pod.run-1")); got != "" {
		t.Errorf("the gone pod after a dismissal: %q", got)
	}
	if got := titles(listed("pc.live")); got != "Keep it?" {
		t.Errorf("a computer in reach lost its question at the service: %q", got)
	}
	if got, _ := old.Collect(ctx(t)); len(got) != 2 {
		t.Errorf("a computer that comes back collects the dismissal and the answer: %+v", got)
	}
	r.clock.Advance(13 * time.Hour)
	if l := listed("pc.live"); titles(l) != "Keep it?" || len(l.Lost) != 0 || l.Questions[0].Answer != nil {
		t.Errorf("a dismissal never collected, 13 hours on: %+v", l)
	}
}
