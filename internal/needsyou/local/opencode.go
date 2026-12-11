package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// OpenCode reads OpenCode's sessions through its own commands, so no database driver is needed: `opencode db` in 1.x,
// the background service's API (`opencode api`) in 2.x, which has no `db`. It tries the one that worked last first and
// remembers which answers. It has no process-to-session record: the session is the latest one in the terminal's folder,
// which is certain only when no other OpenCode terminal shares the folder. A permission prompt leaves no mark there; it
// is taken from hc's `blocked`. Use it by pointer.
type OpenCode struct {
	Run Runner
	Bin string // the program, "opencode" when empty

	viaAPI atomic.Bool // the last read that worked was by the 2.x API
}

// errNoSession is no session of the terminal yet; it is the same for every version, so the other is not tried.
var errNoSession = errors.New("no OpenCode session in the terminal's folder yet")

func (o *OpenCode) Read(ctx context.Context, t Terminal, peers []Terminal, all bool) (Record, error) {
	reads := []func(context.Context, Terminal, []Terminal, bool) (Record, error){o.readDB, o.readAPI} // 2.x refuses `db` at once; 1.x may take `service` for a folder
	apiFirst := o.viaAPI.Load()
	if apiFirst {
		reads[0], reads[1] = reads[1], reads[0]
	}
	var errs []error
	for i, read := range reads {
		rec, err := read(ctx, t, peers, all)
		if err == nil || errors.Is(err, errNoSession) {
			o.viaAPI.Store((i == 0) == apiFirst)
			return rec, err
		}
		errs = append(errs, err)
	}
	return Record{}, errors.Join(errs...)
}

// run runs the program with args and returns what it wrote.
func (o *OpenCode) run(ctx context.Context, args ...string) ([]byte, error) {
	bin := o.Bin
	if bin == "" {
		bin = "opencode"
	}
	r, err := o.Run.Run(ctx, bin, args...)
	if err != nil {
		return nil, err
	}
	if r.Code != 0 {
		return nil, fmt.Errorf("opencode %s failed (%d): %s", args[0], r.Code, strings.TrimSpace(string(r.Err)))
	}
	return r.Out, nil
}

func (*OpenCode) Agent() string { return "opencode" }

// recentWindow is how many of the latest messages a record read takes when the session is not a persistent one: a
// question that is still the last message has only prompts after it.
const recentWindow = 60

func (o *OpenCode) query(ctx context.Context, sql string, out any) error {
	data, err := o.run(ctx, "db", "--format", "json", sql)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func (o *OpenCode) readDB(ctx context.Context, t Terminal, peers []Terminal, all bool) (Record, error) {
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
		return Record{}, errNoSession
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
