package local

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Claude reads Claude Code's records: <dir>/sessions/<pid>.json names the session of the program with that process
// id, and the transcript is <dir>/projects/*/<session>.jsonl. Dir is ~/.claude, or CLAUDE_CONFIG_DIR.
type Claude struct{ Dir string }

func (Claude) Agent() string { return "claude-code" }

type claudeLine struct {
	Type      string                `json:"type"`
	Operation string                `json:"operation"`
	Timestamp string                `json:"timestamp"`
	Sidechain bool                  `json:"isSidechain"`
	PromptSrc string                `json:"promptSource"`
	RowSource string                `json:"rowSource"`
	Origin    struct{ Kind string } `json:"origin"`
	Message   struct {
		ID      string          `json:"id"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type claudeBlock struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	Name      string `json:"name"`
	ID        string `json:"id"`
	ToolUseID string `json:"tool_use_id"`
	Input     struct {
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
	} `json:"input"`
}

// Prompt kinds Claude Code records as a person's own: typed, queued while it worked, an accepted suggestion, pasted or
// spoken. "sdk" and every other origin (task-notification, peer, system, ...) are not.
var claudeOwn = map[string]bool{"typed": true, "queued": true, "suggestion_accepted": true, "pasted": true, "voice": true}

func (c Claude) Read(_ context.Context, t Terminal, _ []Terminal, _ bool) (Record, error) {
	if t.PID == 0 {
		return Record{}, errors.New("hc names no process for the terminal")
	}
	raw, err := os.ReadFile(filepath.Join(c.Dir, "sessions", fmt.Sprint(t.PID)+".json"))
	if err != nil {
		return Record{}, err
	}
	var s struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &s); err != nil || s.SessionID == "" {
		return Record{}, fmt.Errorf("the session file of process %d names no session", t.PID)
	}
	paths, _ := filepath.Glob(filepath.Join(c.Dir, "projects", "*", s.SessionID+".jsonl"))
	if len(paths) == 0 {
		return Record{}, fmt.Errorf("no transcript for session %s", s.SessionID)
	}
	events, err := readJSONL(paths[0], claudeEvents())
	return Record{Session: s.SessionID, Events: events, Certain: true}, err
}

// claudeInterrupted is the line Claude Code writes (rowSource "harness") when a question box is dismissed with Esc.
const claudeInterrupted = "[Request interrupted by user for tool use]"

// claudeEvents turns the lines in order into events. A message's records share its id; it ends in text when the last
// block that is not thinking is text. A question box ends, still as that message's last event, when its tool result
// comes (answered or dismissed) or the interrupted line does: no owner prompt, so the agent's other questions stay.
func claudeEvents() lineReader {
	var events []Event
	var lastID, boxID string
	return lineReader{
		add: func(line []byte) {
			var l claudeLine
			if json.Unmarshal(line, &l) != nil || l.Sidechain {
				return
			}
			at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
			switch l.Type {
			case "assistant":
				text, box, id, ended := claudeEnd(l.Message.Content)
				if !ended {
					return
				}
				boxID = id
				if l.Message.ID != "" && l.Message.ID == lastID && len(events) > 0 && !events[len(events)-1].Prompt {
					events[len(events)-1].Text, events[len(events)-1].Box = text, box
					return
				}
				lastID = l.Message.ID
				events = append(events, Event{At: at, Text: text, Box: box})
			case "user":
				if l.Origin.Kind == "" { // a tool result, or the program's own line
					if n := len(events); n > 0 && events[n-1].Box != "" && claudeClosesBox(l, boxID) {
						events[n-1].Box = ""
					}
					return
				}
				text := claudeText(l.Message.Content)
				owner := l.Origin.Kind == "human" && claudeOwn[l.PromptSrc] && !FromHC(text)
				events = append(events, Event{Prompt: true, Owner: owner, At: at, Text: text})
				lastID = ""
			}
		},
		done: func() []Event { return events },
	}
}

// claudeClosesBox says a record without an origin ends the question box whose tool call has this id.
func claudeClosesBox(l claudeLine, boxID string) bool {
	var blocks []claudeBlock
	_ = json.Unmarshal(l.Message.Content, &blocks)
	for _, b := range blocks {
		if (b.Type == "tool_result" && b.ToolUseID == boxID) || (l.RowSource == "harness" && b.Text == claudeInterrupted) {
			return true
		}
	}
	return false
}

// claudeEnd is the text a message ends in, or the question of the question box it ends in (and its tool call's id).
// ended is false for a message made only of thinking.
func claudeEnd(raw json.RawMessage) (text, box, boxID string, ended bool) {
	var blocks []claudeBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return "", "", "", false
	}
	for i := len(blocks) - 1; i >= 0; i-- {
		switch blocks[i].Type {
		case "thinking", "redacted_thinking":
			continue
		case "text":
			return blocks[i].Text, "", "", true
		case "tool_use":
			if qs := blocks[i].Input.Questions; blocks[i].Name == "AskUserQuestion" && len(qs) > 0 {
				return "", qs[0].Question, blocks[i].ID, true
			}
		}
		return "", "", "", true
	}
	return "", "", "", false
}

func claudeText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []claudeBlock
	_ = json.Unmarshal(raw, &blocks)
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// lineReader reads a JSON-lines record: add gets every complete line, done the result.
type lineReader struct {
	add  func([]byte)
	done func() []Event
}

// readJSONL feeds a file's lines to r. A last line cut short (the program is writing it) is ignored; a file in which
// no line is JSON is an error.
func readJSONL(path string, r lineReader) ([]Event, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 1<<20), 256<<20)
	good, total := 0, 0
	for sc.Scan() {
		line := sc.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		total++
		if json.Valid(line) {
			good++
			r.add(line)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if total > 0 && good == 0 {
		return nil, fmt.Errorf("%s is not a record", path)
	}
	return r.done(), nil
}
