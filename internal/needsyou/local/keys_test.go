package local

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Claims 7 and 8: a question with no key gets the derived one (the issue, then the first and last words of the title, each
// cut to 5 lowercase letters), with no empty part; two questions of one message with one key stay two, as -2.
func TestAQuestionHasItsKeyAndTwoOfOneMessageNeverShareOne(t *testing.T) {
	for _, c := range []struct{ title, want string }{
		{"Keep the rules?", "Q-keep-rules"},
		{"Keep the rules of VRL-1 and more?", "VRL-1-keep-more"},
		{"Keeping everything?", "Q-keepi-every"},
		{"Rename?", "Q-renam"},
		{"Do 42 now?", "Q-do-now"},
		{"42 ?!", "Q"},
	} {
		if got := DerivedKey(c.title); got != c.want {
			t.Errorf("DerivedKey(%q) = %q, want %q", c.title, got, c.want)
		}
	}
	for key, want := range map[string]string{"VRL-989-rules": "VRL-989", "Q-rules": "", "rules-VRL-9": "", "VRL-12": "VRL-12"} {
		if got := IssueOf(key); got != want {
			t.Errorf("IssueOf(%q) = %q, want %q", key, got, want)
		}
	}
	b, _ := ParseBlock("**Needs you**\n\n**Question A:** One?\n**Key:** `same`\n\n**Question B:** Two?\n**Key:** same\n\n**Question C:** Three?\n**Key:** same\n\n**Question D:** Four?")
	var keys []string
	for _, q := range b.Questions {
		keys = append(keys, q.Key)
	}
	if strings.Join(keys, " ") != "same same-2 same-3 Q-four" {
		t.Errorf("keys %q: a key an agent uses twice in one message must still be two lines", keys)
	}
	for _, q := range Open(Terminal{}, Record{Session: "s", Certain: true, Events: []Event{{Text: "**Needs you**\n**Question:** One?\n**Key:** k\n\n**Question:** Two?\n**Key:** k"}}}, nil, nil) {
		keys = append(keys, q.AgentKey)
	}
	if len(keys) != 6 || keys[4] != "k" || keys[5] != "k-2" {
		t.Errorf("the lines of that message: %q", keys)
	}
}

// events is a record of one agent's messages and the owner's prompts, a minute apart from t0.
func events(msgs ...string) Record {
	rec := Record{Session: "s", Certain: true}
	for i, m := range msgs {
		prompt := strings.HasPrefix(m, "> ")
		rec.Events = append(rec.Events, Event{Prompt: prompt, Text: strings.TrimPrefix(m, "> "), At: t0.Add(time.Duration(i) * time.Minute)})
	}
	return rec
}

func keysOf(qs []needsyou.Question) string {
	var out []string
	for _, q := range qs {
		out = append(out, q.AgentKey)
	}
	return strings.Join(out, " ")
}

const askK = "**Needs you**\n**Question:** Keep it?\n**Key:** %s\n"

// Done when: a keyed question stays through the owner's prompts and the agent's messages; `Settled: <key>` clears it
// first, last or between, with no block, but not inside a code fence; a question the agent asks again under its key keeps
// its line and its first time with the new title; a last-message line nobody keyed goes at the next message.
func TestAKeyedQuestionStaysUntilItsKeyIsSettled(t *testing.T) {
	ask := fmt.Sprintf(askK, "k1") + fmt.Sprintf(askK[len("**Needs you**\n"):], "k2")
	open := func(msgs ...string) string { return keysOf(Open(Terminal{}, events(msgs...), nil, nil)) }
	if got := open(ask, "> go on", "Just talk.", "> and more"); got != "k1 k2" {
		t.Errorf("after prompts and messages: %q", got)
	}
	for _, c := range []struct{ name, message, want string }{
		{"first", "**Settled:** k1\n\nSome talk.", "k2"},
		{"last", "Some talk.\n\n**Settled:** k1", "k2"},
		{"between", "Some talk.\n**Settled:** `k1`\nMore talk.\n\n---\n**Needs you**\n**Question:** Other?\n**Key:** k3\n", "k2 k3"},
		{"two keys", "**Settled:** k2, k1", ""},
	} {
		if got := open(ask, c.message); got != c.want {
			t.Errorf("settled %s: %q, want %q", c.name, got, c.want)
		}
	}
	if got := open(ask, "Quoting the format:\n```\n**Settled:** k1\n```\nDone."); got != "k1 k2" {
		t.Errorf("a Settled inside a code fence cleared %q", got)
	}

	reworded := fmt.Sprintf("**Needs you**\n**Question:** Keep it for now?\n**Key:** %s\n", "k1")
	got := Open(Terminal{}, events(ask, "> hm", reworded), nil, nil)
	if len(got) != 2 || got[0].Title != "Keep it for now?" || !got[0].AskedAt.Equal(t0) || !got[1].AskedAt.Equal(t0) {
		t.Errorf("a reworded question under its key: %+v", got)
	}

	plain := "**Needs you**\nTwo things.\n\n**A. Where?** 1. Here 2. There"
	if got := open(ask, "Shall I go on?", "> yes", "Working."); got != "k1 k2" {
		t.Errorf("a plain line went at the next message only: %q", got)
	}
	if open("> hi", plain, "> yes") == "" || open(plain, "Working.") != "" {
		t.Errorf("an unreadable marked message must stay until the next message: %q, then %q", open("> hi", plain, "> yes"), open(plain, "Working."))
	}
}

// Claim 9: a question cleared by an answer or a dismissal stays gone while its asking message is no later than the
// clearing, and shows when the agent asks it again.
func TestAClearedQuestionShowsAgainWhenAskedAgain(t *testing.T) {
	ask := fmt.Sprintf(askK, "k1")
	rec := events(ask, "Working.", ask) // asked at t0, t0+2m
	cleared := []Clearing{{Session: "s", Key: "k1", At: t0.Add(time.Minute)}}
	if got := keysOf(Open(Terminal{}, Record{Session: "s", Certain: true, Events: rec.Events[:2]}, nil, cleared)); got != "" {
		t.Errorf("the cleared question came back: %q", got)
	}
	if got := Open(Terminal{}, rec, nil, cleared); len(got) != 1 || !got[0].AskedAt.Equal(t0.Add(2*time.Minute)) {
		t.Errorf("asked again after the clearing: %+v", got)
	}
	if got := keysOf(Open(Terminal{}, Record{Session: "other", Certain: true, Events: rec.Events[:1]}, nil, cleared)); got != "k1" {
		t.Errorf("a clearing of another session's key cleared this one: %q", got)
	}
}

// Claims 3 and 4, and 9 through a whole sync: a dismissal types nothing, is confirmed as delivered and clears its line; an
// answer that was typed clears its line too, though the agent never settles it; both stay gone after the delivery memory
// (seven days) is pruned; asked again, the question shows.
func TestADismissedOrAnsweredQuestionStaysGoneAfterTheDeliveryMemoryIsPruned(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.hc.onSend = func(_, text string) { r.claude.prompt("sess-a", "human", "typed", text) }
	r.claude.say("sess-a", format("Dismissed?"))
	r.claude.say("sess-a", format("Answered?"))
	if got := titlesOf(r.run()); got != "Answered?|Dismissed?" {
		t.Fatalf("asked: %q", got)
	}
	r.bus.dismiss("d1", "sess-a", slug("Dismissed?"))
	r.bus.answer("a1", "sess-a", "Answered?", "yes")
	r.run() // dismisses; types the answer
	r.run() // sees the prompt, confirms
	if len(r.hc.sent) != 1 || r.hc.sent[0] != "t1: "+slug("Answered?")+": yes" || r.bus.confirmed["d1"] != "delivered" || r.bus.confirmed["a1"] != "delivered" {
		t.Fatalf("typed %v, confirmed %v: the dismissal types nothing and both are delivered", r.hc.sent, r.bus.confirmed)
	}
	if got := titlesOf(r.run()); got != "" {
		t.Fatalf("after both: %q", got)
	}

	r.now = r.now.Add(8 * 24 * time.Hour)
	r.claude.say("sess-a", format("Third?"))
	r.run()
	r.bus.answer("a2", "sess-a", "Third?", "ok")
	r.run()
	r.run() // typing a new answer saves, and so prunes, the delivery memory
	if d, _ := r.s.Store.Deliveries(); len(d.Entries) != 1 {
		t.Fatalf("the memory was not pruned: %+v", d.Entries)
	}
	if got := titlesOf(r.run()); got != "" {
		t.Errorf("after the memory was pruned the cleared questions came back: %q", got)
	}
	r.claude.say("sess-a", format("Dismissed?"))
	if got := titlesOf(r.run()); got != "Dismissed?" {
		t.Errorf("asked again under its key: %q", got)
	}
}

// Done when: an OpenCode question older than the last 60 messages stays listed, with either of its programs.
func TestAnOpenCodeQuestionPastSixtyMessagesStaysListed(t *testing.T) {
	for _, v2 := range []bool{false, true} {
		r := newRig(t)
		oc := &fakeOpenCode{cwd: "/work", v2: v2}
		oc.say(format("Old one?"))
		for i := 0; i < 70; i++ {
			oc.prompt("go on", false)
		}
		r.s.Readers = []Reader{&OpenCode{Run: oc}}
		r.hc.set(Terminal{Address: "t1", Agent: "opencode", Cwd: "/work"})
		if got := titlesOf(r.run()); got != "Old one?" {
			t.Errorf("v2=%v: %q", v2, got)
		}
	}
}

// An answer is typed with its key in front, so an agent with several open questions never settles another one for it.
func TestAnAnswerIsTypedWithItsKey(t *testing.T) {
	r := newRig(t)
	r.addClaude("t1", 101, "sess-a")
	r.claude.say("sess-a", format("First?")+"\n"+format("Second?"))
	r.run()
	r.bus.answer("a1", "sess-a", "Second?", "go ahead")
	r.run()
	if len(r.hc.sent) != 1 || !strings.HasPrefix(r.hc.sent[0], "t1: "+slug("Second?")+": ") || !strings.HasSuffix(r.hc.sent[0], "go ahead") {
		t.Errorf("typed %v; the text starts with the question's key", r.hc.sent)
	}
}

// A question of a session that shares its folder only goes to its tab, yet the owner may dismiss it; a question box's line
// may not be dismissed.
func TestASharedFolderQuestionCanBeDismissedAndAQuestionBoxCannot(t *testing.T) {
	r := newRig(t)
	oc := &fakeOpenCode{cwd: "/work"}
	oc.say(format("Which one?"))
	r.s.Readers = append(r.s.Readers, &OpenCode{Run: oc})
	r.hc.set(Terminal{Address: "t3", Agent: "opencode", Cwd: "/work"})
	r.hc.set(Terminal{Address: "t4", Agent: "opencode", Cwd: "/work"})
	var lines []needsyou.Question
	for _, q := range r.run().Sources[0].Questions {
		lines = append(lines, q.Question)
	}
	if len(lines) != 1 || lines[0].Kind != needsyou.KindGoToTab || !lines[0].Asked {
		t.Fatalf("the shared-folder question: %+v; it is a go-to-tab line that was asked", lines)
	}
	r.bus.dismiss("d1", "ses_1", slug("Which one?"))
	r.run() // dismisses
	if got := titlesOf(r.run()); got != "" || r.bus.confirmed["d1"] != "delivered" {
		t.Errorf("after the dismissal: %q, confirmed %q", got, r.bus.confirmed["d1"])
	}

	oc.box("Pick a pet?")
	m := r.run()
	if q := m.Sources[0].Questions[0]; q.Asked || q.Kind != needsyou.KindGoToTab {
		t.Fatalf("a question box line: %+v", q.Question)
	}
	r.bus.dismiss("d2", "ses_1", "Question box: Pick a pet?")
	r.run()
	if got := titlesOf(r.run()); got != "Question box: Pick a pet?" || !strings.Contains(r.bus.confirmed["d2"], "only a question") {
		t.Errorf("the box line: %q, confirmed %q; it stays", got, r.bus.confirmed["d2"])
	}
}

// A long OpenCode 2.x session is read whole once; after that a tick asks for its newest page only, and a question asked far
// back stays listed. A session that moved on by more than a page between ticks is read back again.
func TestALongOpenCodeSessionIsReadWithOneCallAfterTheFirstTick(t *testing.T) {
	r := newRig(t)
	oc := &fakeOpenCode{cwd: "/work", v2: true}
	oc.say(format("Old one?"))
	for i := 0; i < 450; i++ {
		oc.prompt("go on", false)
	}
	r.s.Readers = []Reader{&OpenCode{Run: oc}}
	r.hc.set(Terminal{Address: "t1", Agent: "opencode", Cwd: "/work"})
	if got := titlesOf(r.run()); got != "Old one?" || oc.messageCalls != 3 {
		t.Fatalf("first tick: %q after %d message calls, want the question after 3", got, oc.messageCalls)
	}
	oc.say("Working.")
	oc.messageCalls = 0
	if got := titlesOf(r.run()); got != "Old one?" || oc.messageCalls != 1 {
		t.Errorf("second tick: %q after %d message calls, want the question after 1", got, oc.messageCalls)
	}
	for i := 0; i < 250; i++ {
		oc.prompt("and on", false)
	}
	oc.messageCalls = 0
	if got := titlesOf(r.run()); got != "Old one?" || oc.messageCalls != 4 {
		t.Errorf("after 250 new messages: %q after %d message calls, want the question after 4 (read back)", got, oc.messageCalls)
	}
}
