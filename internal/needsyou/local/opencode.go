package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// OpenCode reads OpenCode's database through its own `opencode db` command, so no database driver is needed. It has no
// process-to-session record: the session is the latest one in the terminal's folder, which is certain only when no other
// OpenCode terminal shares the folder. A permission prompt leaves no mark there; it is taken from hc's `blocked`.
type OpenCode struct {
	Run Runner
	Bin string // the program, "opencode" when empty
}

func (OpenCode) Agent() string { return "opencode" }

// recentWindow is how many of the latest messages a record read takes when the session is not a persistent one: a
// question that is still the last message has only prompts after it.
const recentWindow = 60

func (o OpenCode) query(ctx context.Context, sql string, out any) error {
	bin := o.Bin
	if bin == "" {
		bin = "opencode"
	}
	r, err := o.Run.Run(ctx, bin, "db", "--format", "json", sql)
	if err != nil {
		return err
	}
	if r.Code != 0 {
		return fmt.Errorf("opencode db failed (%d): %s", r.Code, strings.TrimSpace(string(r.Err)))
	}
	return json.Unmarshal(r.Out, out)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func (o OpenCode) Read(ctx context.Context, t Terminal, peers []Terminal, all bool) (Record, error) {
	var sessions []struct {
		ID      string `json:"id"`
		Dir     string `json:"directory"`
		Created int64  `json:"time_created"`
	}
	if err := o.query(ctx, "select id, directory, time_created from session where parent_id is null order by time_updated desc limit 50", &sessions); err != nil {
		return Record{}, err
	}
	id := ""
	for _, s := range sessions {
		if sameDir(s.Dir, t.Cwd) && s.Created >= t.CreatedMS {
			id = s.ID
			break
		}
	}
	if id == "" {
		return Record{}, errors.New("no OpenCode session in the terminal's folder yet")
	}
	window := fmt.Sprintf("and m.id in (select id from message where session_id = %s order by time_created desc limit %d)", quote(id), recentWindow)
	if all {
		window = ""
	}
	var rows []struct {
		ID      string `json:"mid"`
		Created int64  `json:"time_created"`
		Data    string `json:"md"`
		Type    string `json:"pt"`
		Text    string `json:"txt"`
		Synth   any    `json:"syn"`
		Tool    string `json:"tl"`
		Status  string `json:"st"`
		Box     string `json:"qq"`
	}
	sql := "select m.id as mid, m.time_created, m.data as md, json_extract(p.data,'$.type') as pt, json_extract(p.data,'$.text') as txt, " +
		"json_extract(p.data,'$.synthetic') as syn, json_extract(p.data,'$.tool') as tl, json_extract(p.data,'$.state.status') as st, " +
		"json_extract(p.data,'$.state.input.questions[0].question') as qq from message m left join part p on p.message_id = m.id " +
		"where m.session_id = " + quote(id) + " " + window + " order by m.time_created, m.id, p.time_created, p.id"
	if err := o.query(ctx, sql, &rows); err != nil {
		return Record{}, err
	}
	var events []Event
	synthetic := map[int]bool{} // prompts the program wrote itself, not the owner
	lastMsg := ""
	for _, r := range rows {
		var m struct {
			Role string `json:"role"`
		}
		if json.Unmarshal([]byte(r.Data), &m) != nil {
			continue
		}
		if r.ID != lastMsg {
			lastMsg = r.ID
			events = append(events, Event{Prompt: m.Role == "user", At: time.UnixMilli(r.Created)})
		}
		e := &events[len(events)-1]
		switch {
		case e.Prompt && r.Type == "text":
			if s, _ := r.Synth.(float64); s != 0 || r.Synth == true {
				synthetic[len(events)-1] = true
			}
			e.Text += r.Text
		case !e.Prompt && r.Type == "text":
			e.Text, e.Box = r.Text, ""
		case !e.Prompt && r.Type != "step-start" && r.Type != "step-finish" && r.Type != "reasoning" && r.Type != "":
			e.Text, e.Box = "", "" // it ends in a tool call
			if r.Tool == "question" && r.Status == "running" {
				e.Box = r.Box
			}
		}
	}
	for i := range events {
		if events[i].Prompt {
			events[i].Owner = events[i].Text != "" && !synthetic[i] && !FromHC(events[i].Text)
		}
	}
	return Record{Session: id, Events: events, Certain: alone(t, peers)}, nil
}
