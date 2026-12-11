package local

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeOpenCode answers `opencode db` as the program does: sessions, then message rows with a part each.
type fakeOpenCode struct {
	cwd  string
	msgs []ocMessage
	n    int
}

type ocMessage struct {
	role  string
	parts []ocPart
}

type ocPart struct {
	kind, text   string
	synthetic    bool
	tool, status string
}

func (f *fakeOpenCode) Run(_ context.Context, _ string, args ...string) (Result, error) {
	sql := args[len(args)-1]
	if strings.Contains(sql, "from session") {
		out, _ := json.Marshal([]map[string]any{{"id": "ses_1", "directory": f.cwd, "time_created": t0.UnixMilli()}})
		return Result{Out: out}, nil
	}
	var rows []map[string]any
	for i, m := range f.msgs {
		data, _ := json.Marshal(map[string]any{"role": m.role})
		for _, p := range m.parts {
			syn := 0
			if p.synthetic {
				syn = 1
			}
			rows = append(rows, map[string]any{"mid": fmt.Sprint("msg_", i), "time_created": t0.Add(time.Duration(i) * time.Minute).UnixMilli(),
				"md": string(data), "pt": p.kind, "txt": p.text, "syn": syn, "tl": p.tool, "st": p.status, "qq": p.text})
		}
	}
	out, _ := json.Marshal(rows)
	return Result{Out: out}, nil
}

func (f *fakeOpenCode) say(text string) {
	f.msgs = append(f.msgs, ocMessage{"assistant", []ocPart{{kind: "step-start"}, {kind: "text", text: text}, {kind: "step-finish"}}})
}

// box is a message that ends in a question box that is still waiting.
func (f *fakeOpenCode) box(question string) {
	f.msgs = append(f.msgs, ocMessage{"assistant", []ocPart{{kind: "step-start"}, {kind: "tool", tool: "question", status: "running", text: question}}})
}

func (f *fakeOpenCode) prompt(text string, synthetic bool) {
	f.msgs = append(f.msgs, ocMessage{"user", []ocPart{{kind: "text", text: text, synthetic: synthetic}}})
}

// piDir builds PI session files as PI writes them (session-format.md).
type piDir struct {
	t    *testing.T
	dir  string
	n    int
	file string
}

func (p *piDir) add(v any) {
	p.t.Helper()
	data, _ := json.Marshal(v)
	f, err := os.OpenFile(p.file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		p.t.Fatal(err)
	}
	defer f.Close()
	f.Write(append(data, '\n'))
}

func (p *piDir) message(role string, content any) {
	p.n++
	p.add(map[string]any{"type": "message", "id": fmt.Sprint("e", p.n), "timestamp": t0.Add(time.Duration(p.n) * time.Minute).Format(time.RFC3339Nano),
		"message": map[string]any{"role": role, "content": content}})
}

func (p *piDir) say(text string) {
	p.message("assistant", []any{map[string]any{"type": "text", "text": text}})
}

// A harness is one of the three programs, with what a test does to its record.
type harness struct {
	name   string
	rig    func(r *rig, address string) // adds a live terminal with an empty session
	say    func(text string)
	owner  map[string]func() // prompts the record has as a person's own
	notOwn map[string]func() // prompts it has as anything else
}

func (r *rig) harnesses() []harness {
	cd := r.claude
	claude := harness{
		name: "claude-code",
		rig:  func(r *rig, address string) { r.addClaude(address, 100, "sess-c") },
		say:  func(text string) { cd.say("sess-c", text) },
		owner: map[string]func(){
			"typed":               func() { cd.prompt("sess-c", "human", "typed", "go on") },
			"queued":              func() { cd.prompt("sess-c", "human", "queued", "go on") },
			"accepted suggestion": func() { cd.prompt("sess-c", "human", "suggestion_accepted", "go on") },
		},
		notOwn: map[string]func(){
			"hc tag": func() { cd.prompt("sess-c", "human", "typed", `<hc from="t1">go on</hc>`) },
			"hc note": func() {
				cd.prompt("sess-c", "human", "typed", "<hc>t2 helper is blocked (permission). See: hc read t2</hc>")
			},
			"task notification": func() { cd.prompt("sess-c", "task-notification", "", "<task-notification>done</task-notification>") },
			"another agent":     func() { cd.prompt("sess-c", "peer", "system", "from another agent") },
			"sdk":               func() { cd.prompt("sess-c", "human", "sdk", "scheduled") },
		},
	}
	oc := &fakeOpenCode{cwd: "/work"}
	opencode := harness{
		name: "opencode",
		rig: func(r *rig, address string) {
			r.s.Readers = append(r.s.Readers, OpenCode{Run: oc})
			r.hc.set(Terminal{Address: address, Agent: "opencode", Cwd: "/work", PID: 200})
		},
		say:    oc.say,
		owner:  map[string]func(){"typed": func() { oc.prompt("go on", false) }},
		notOwn: map[string]func(){"hc tag": func() { oc.prompt(`<hc from="t1">go on</hc>`, false) }, "synthetic": func() { oc.prompt("injected", true) }},
	}
	pi := &piDir{t: r.t, dir: r.t.TempDir()}
	pi.file = filepath.Join(pi.dir, "sessions", piFolder("/work"), "2030-01-01T10-00-00_sess-p.jsonl")
	os.MkdirAll(filepath.Dir(pi.file), 0o755)
	pi.add(map[string]any{"type": "session", "version": 3, "id": "sess-p", "cwd": "/work"})
	pii := harness{
		name: "pi",
		rig: func(r *rig, address string) {
			r.s.Readers = append(r.s.Readers, Pi{Dir: pi.dir})
			r.hc.set(Terminal{Address: address, Agent: "pi", Cwd: "/work", PID: 300})
		},
		say:    pi.say,
		owner:  map[string]func(){"typed": func() { pi.message("user", "go on") }},
		notOwn: map[string]func(){"hc tag": func() { pi.message("user", `<hc from="t1">go on</hc>`) }, "extension message": func() { pi.message("custom", "injected") }},
	}
	return []harness{claude, opencode, pii}
}
