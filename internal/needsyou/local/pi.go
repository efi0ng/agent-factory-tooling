package local

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Pi reads PI's session files, <dir>/sessions/--<folder>--/<time>_<session>.jsonl, where <folder> is the terminal's
// folder without its leading slash and with `/`, `\` and `:` made `-`. It has no process-to-session record: the session
// is the folder's latest file, certain only when no other PI terminal shares the folder. Dir is ~/.pi/agent, or
// PI_CODING_AGENT_DIR.
type Pi struct{ Dir string }

func (Pi) Agent() string { return "pi" }

func piFolder(cwd string) string {
	r := strings.NewReplacer("/", "-", "\\", "-", ":", "-")
	return "--" + r.Replace(strings.TrimLeft(cwd, "/\\")) + "--"
}

type piLine struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

func (p Pi) Read(_ context.Context, t Terminal, peers []Terminal, _ bool) (Record, error) {
	files, _ := filepath.Glob(filepath.Join(p.Dir, "sessions", piFolder(t.Cwd), "*.jsonl"))
	var newest string
	var newestMod time.Time
	for _, f := range files {
		if st, err := os.Stat(f); err == nil && st.ModTime().After(newestMod) && st.ModTime().UnixMilli() >= t.CreatedMS {
			newest, newestMod = f, st.ModTime()
		}
	}
	if newest == "" {
		return Record{}, errors.New("no PI session in the terminal's folder yet")
	}
	session := strings.TrimSuffix(filepath.Base(newest), ".jsonl")
	if i := strings.LastIndex(session, "_"); i >= 0 {
		session = session[i+1:]
	}
	var events []Event
	_, err := readJSONL(newest, lineReader{
		add: func(line []byte) {
			var l piLine
			if json.Unmarshal(line, &l) != nil || l.Type != "message" {
				return
			}
			at, _ := time.Parse(time.RFC3339Nano, l.Timestamp)
			switch l.Message.Role {
			case "user":
				text := claudeText(l.Message.Content)
				events = append(events, Event{Prompt: true, Owner: !FromHC(text), At: at, Text: text})
			case "assistant":
				text, _, _, ended := claudeEnd(l.Message.Content)
				if ended {
					events = append(events, Event{At: at, Text: text})
				}
			}
		},
		done: func() []Event { return events },
	})
	return Record{Session: session, Events: events, Certain: alone(t, peers)}, err
}
