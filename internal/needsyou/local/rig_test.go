package local

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

var t0 = time.Date(2030, 1, 1, 10, 0, 0, 0, time.UTC)

// fakeHC is hc: terminals, what they report and what is typed into them. onSend lets a test make the session record the
// prompt, as the program would.
type fakeHC struct {
	mu        sync.Mutex
	terminals map[string]Terminal
	sent      []string // "address: text"
	sendErr   error
	onSend    func(address, text string)
}

func (h *fakeHC) Terminals(_ context.Context, agents []string) ([]Terminal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Terminal
	for _, t := range h.terminals {
		if slices.Contains(agents, t.Agent) {
			out = append(out, t)
		}
	}
	slices.SortFunc(out, func(a, b Terminal) int { return strings.Compare(a.Address, b.Address) })
	return out, nil
}

func (h *fakeHC) Get(_ context.Context, address string) (Terminal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	t, ok := h.terminals[address]
	if !ok {
		return Terminal{}, ErrGone
	}
	return t, nil
}

func (h *fakeHC) Send(_ context.Context, address, text string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sendErr != nil {
		return h.sendErr
	}
	// Unlike hc, it does not refuse a blocked terminal: the program itself must never ask it to type there.
	h.sent = append(h.sent, address+": "+text)
	if h.onSend != nil {
		h.onSend(address, text)
	}
	return nil
}

func (h *fakeHC) set(t Terminal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.terminals[t.Address] = t
}

// fakeBus is the service as a source sees it: it keeps the last list put and the answers the test makes.
type fakeBus struct {
	mu         sync.Mutex
	source     string
	puts       [][]needsyou.Question
	list       []needsyou.Question
	answers    []needsyou.Answer
	confirmed  map[string]string // id -> "delivered" or the reason
	others     []needsyou.SourceView
	down       bool // the service is out of reach
	confirmErr bool
	refuse     bool // a put is refused whole
}

func newBus(source string) *fakeBus { return &fakeBus{source: source, confirmed: map[string]string{}} }

func (b *fakeBus) Put(_ context.Context, q []needsyou.Question) (needsyou.Reply, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch {
	case b.down:
		return needsyou.Reply{}, fmt.Errorf("the needs-you service did not answer")
	case b.refuse:
		return needsyou.Reply{Error: "a question needs a session and a title"}, fmt.Errorf("a question needs a session and a title")
	}
	b.puts = append(b.puts, q)
	b.list = q
	return needsyou.Reply{OK: true}, nil
}

func (b *fakeBus) Collect(context.Context) ([]needsyou.Answer, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down {
		return nil, fmt.Errorf("down")
	}
	var out []needsyou.Answer
	for _, a := range b.answers {
		if _, done := b.confirmed[a.ID]; !done {
			out = append(out, a)
		}
	}
	return out, nil
}

func (b *fakeBus) Confirm(_ context.Context, id string, delivered bool, reason string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down || b.confirmErr {
		return fmt.Errorf("down")
	}
	if delivered {
		reason = "delivered"
	}
	b.confirmed[id] = reason
	return nil
}

func (b *fakeBus) List(context.Context) ([]needsyou.SourceView, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down {
		return nil, fmt.Errorf("down")
	}
	mine := needsyou.SourceView{Source: b.source}
	for _, q := range b.list {
		mine.Questions = append(mine.Questions, needsyou.QuestionView{Question: q})
	}
	return append([]needsyou.SourceView{mine}, b.others...), nil
}

// answer is the owner's answer to the open question of b's source that format(title) asks.
func (b *fakeBus) answer(id, session, title, text string) needsyou.Answer {
	return b.answerKey(id, session, slug(title), text)
}

// dismiss is the owner's dismissal of the open question under key.
func (b *fakeBus) dismiss(id, session, key string) needsyou.Answer {
	a := b.answerKey(id, session, key, "")
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answers[len(b.answers)-1].Dismiss = true
	a.Dismiss = true
	return a
}

func (b *fakeBus) answerKey(id, session, key, text string) needsyou.Answer {
	a := needsyou.Answer{ID: id, Source: b.source, Session: session, AgentKey: key, Title: key, Text: text, At: t0, State: needsyou.StatePending}
	b.mu.Lock()
	b.answers = append(b.answers, a)
	b.mu.Unlock()
	return a
}

// claudeDir builds Claude Code records as Claude Code writes them (fields taken from real records of version 2.1.337).
type claudeDir struct {
	t     *testing.T
	dir   string
	clock func() time.Time // each record is a minute after the last, on the rig's clock
	n     int
}

func newClaudeDir(t *testing.T, clock func() time.Time) *claudeDir {
	return &claudeDir{t: t, dir: t.TempDir(), clock: clock}
}

func (c *claudeDir) session(pid int, id string) {
	c.t.Helper()
	os.MkdirAll(filepath.Join(c.dir, "sessions"), 0o755)
	os.MkdirAll(filepath.Join(c.dir, "projects", "-work"), 0o755)
	write(c.t, filepath.Join(c.dir, "sessions", fmt.Sprint(pid)+".json"), fmt.Sprintf(`{"pid":%d,"sessionId":%q}`, pid, id))
	write(c.t, c.path(id), "")
}

func (c *claudeDir) path(id string) string {
	return filepath.Join(c.dir, "projects", "-work", id+".jsonl")
}

func (c *claudeDir) next(string) string { return c.clock().Format(time.RFC3339Nano) }

func (c *claudeDir) line(id string, v any) {
	data, _ := json.Marshal(v)
	f, err := os.OpenFile(c.path(id), os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		c.t.Fatal(err)
	}
	defer f.Close()
	f.Write(append(data, '\n'))
}

// say is an assistant message that ends in text (one record, as a text block arrives).
func (c *claudeDir) say(id, text string) {
	c.n++
	c.line(id, map[string]any{"type": "assistant", "timestamp": c.next(id), "message": map[string]any{"id": fmt.Sprint("m", c.n), "role": "assistant",
		"content": []any{map[string]any{"type": "text", "text": text}}}})
}

// work is an assistant message that ends in a tool call.
func (c *claudeDir) work(id string) {
	c.n++
	c.line(id, map[string]any{"type": "assistant", "timestamp": c.next(id), "message": map[string]any{"id": fmt.Sprint("m", c.n), "role": "assistant",
		"content": []any{map[string]any{"type": "tool_use", "name": "Bash"}}}})
}

// box is an assistant message that ends in an AskUserQuestion call.
func (c *claudeDir) box(id, toolID, question string) {
	c.n++
	c.line(id, map[string]any{"type": "assistant", "timestamp": c.next(id), "message": map[string]any{"id": fmt.Sprint("m", c.n), "role": "assistant",
		"content": []any{map[string]any{"type": "tool_use", "id": toolID, "name": "AskUserQuestion", "input": map[string]any{"questions": []any{map[string]any{"question": question}}}}}}})
}

// result is the user record without an origin that answers (or, with isError, rejects) a tool call; interrupted is the
// line the program adds when a box is dismissed.
func (c *claudeDir) result(id, toolID string, isError bool) {
	c.line(id, map[string]any{"type": "user", "timestamp": c.next(id), "message": map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "tool_result", "tool_use_id": toolID, "is_error": isError, "content": "x"}}}})
}

func (c *claudeDir) interrupted(id string) {
	c.line(id, map[string]any{"type": "user", "timestamp": c.next(id), "rowSource": "harness", "message": map[string]any{"role": "user",
		"content": []any{map[string]any{"type": "text", "text": "[Request interrupted by user for tool use]"}}}})
}

// prompt is a user record: origin kind and prompt source as the program writes them.
func (c *claudeDir) prompt(id, origin, source, text string) {
	rec := map[string]any{"type": "user", "timestamp": c.next(id), "promptSource": source, "message": map[string]any{"role": "user", "content": text}}
	if origin != "" {
		rec["origin"] = map[string]any{"kind": origin}
	}
	c.line(id, rec)
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

const ask = "Working on it.\n\n---\n**Needs you**\n\n**Question:** %s\n**Key:** %s\n**Issue:** ABC-1\n**Why:** because\n1. **Yes (recommended):** do it\n2. **No:** do not\n\n---"

// format is a message that asks title under the key slug(title).
func format(title string) string { return fmt.Sprintf(ask, title, slug(title)) }

// slug is title as a key: lowercase words joined by dashes.
func slug(title string) string {
	return strings.Trim(strings.Join(strings.FieldsFunc(strings.ToLower(title), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }), "-"), "-")
}

// rig wires a Syncer to the fakes with a state folder of its own.
type rig struct {
	t      *testing.T
	s      *Syncer
	hc     *fakeHC
	bus    *fakeBus
	claude *claudeDir
	now    time.Time
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, hc: &fakeHC{terminals: map[string]Terminal{}}, bus: newBus("pc.test"), now: t0}
	r.claude = newClaudeDir(t, func() time.Time { r.now = r.now.Add(time.Minute); return r.now })
	r.s = &Syncer{Source: "pc.test", Store: Store{Dir: t.TempDir()}, Bus: r.bus, HC: r.hc, Readers: []Reader{Claude{Dir: r.claude.dir}},
		Now: func() time.Time { return r.now }}
	return r
}

// claude adds a live Claude Code terminal with its session.
func (r *rig) addClaude(address string, pid int, session string) {
	r.claude.session(pid, session)
	r.hc.set(Terminal{Address: address, Agent: "claude-code", Cwd: "/work", PID: pid, Status: "done", StatusAt: t0})
}

// run is one sync, typing included.
func (r *rig) run() Merged {
	r.t.Helper()
	m, deliver, err := r.s.Sync(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	if deliver != nil {
		deliver(context.Background())
	}
	return m
}

func titlesOf(m Merged) string {
	var out []string
	for _, s := range m.Sources {
		for _, q := range s.Questions {
			out = append(out, q.Title)
		}
	}
	return strings.Join(out, "|")
}
