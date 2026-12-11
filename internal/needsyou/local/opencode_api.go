package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// apiPage is how many messages one call of the API returns at most (its own ceiling is 200); a persistent session's
// whole record is read up to apiPages of them.
const (
	apiPage  = 200
	apiPages = 10
)

type apiSession struct {
	ID   string `json:"id"`
	Time struct {
		Created int64 `json:"created"`
		Updated int64 `json:"updated"`
	} `json:"time"`
	Location struct {
		Directory string `json:"directory"`
	} `json:"location"`
}

type apiMessage struct {
	Type string `json:"type"`
	Text string `json:"text"`
	Time struct {
		Created int64 `json:"created"`
	} `json:"time"`
	Content []struct {
		Type  string `json:"type"`
		Text  string `json:"text"`
		Name  string `json:"name"`
		State struct {
			Status string `json:"status"`
			Input  struct {
				Questions []struct {
					Question string `json:"question"`
				} `json:"questions"`
			} `json:"input"`
		} `json:"state"`
	} `json:"content"`
}

// readAPI reads OpenCode 2.x through its background service: `opencode api` starts the service when none runs, so the
// service is asked about first, with `service status` (a URL when it runs, "stopped" when not). Three short programs a
// read (about 0.2 s each), of which only the last grows with the record, and none without an OpenCode terminal.
func (o *OpenCode) readAPI(ctx context.Context, t Terminal, peers []Terminal, all bool) (Record, error) {
	status, err := o.run(ctx, "service", "status")
	if err != nil {
		return Record{}, err
	}
	if !strings.HasPrefix(strings.TrimSpace(string(status)), "http") {
		return Record{}, errors.New("OpenCode's background service is not running")
	}
	var list struct {
		Data []apiSession `json:"data"`
	}
	if err := o.api(ctx, &list, "session.list", "directory="+t.Cwd, "parentID=null", "limit=20"); err != nil {
		return Record{}, err
	}
	var latest *apiSession
	for i, s := range list.Data {
		if s.Time.Created >= t.CreatedMS && sameDir(s.Location.Directory, t.Cwd) && (latest == nil || s.Time.Updated > latest.Time.Updated) {
			latest = &list.Data[i]
		}
	}
	if latest == nil {
		return Record{}, errNoSession
	}
	limit, pages := recentWindow, 1
	if all {
		limit, pages = apiPage, apiPages
	}
	var newestFirst []apiMessage
	for cursor := ""; pages > 0; pages-- {
		args := []string{"sessionID=" + latest.ID, fmt.Sprint("limit=", limit), "order=desc"}
		if cursor != "" {
			args = []string{"sessionID=" + latest.ID, fmt.Sprint("limit=", limit), "cursor=" + cursor}
		}
		var page struct {
			Data   []apiMessage `json:"data"`
			Cursor struct {
				Next string `json:"next"`
			} `json:"cursor"`
		}
		if err := o.api(ctx, &page, "session.message.list", args...); err != nil {
			return Record{}, err
		}
		newestFirst = append(newestFirst, page.Data...)
		if len(page.Data) < limit || page.Cursor.Next == "" {
			break
		}
		cursor = page.Cursor.Next
	}
	var events []Event
	for i := len(newestFirst) - 1; i >= 0; i-- {
		if e, ok := apiEvent(newestFirst[i]); ok {
			events = append(events, e)
		}
	}
	return Record{Session: latest.ID, Events: events, Certain: alone(t, peers)}, nil
}

// api calls one operation of the service with its parameters (key=value) and decodes the answer.
func (o *OpenCode) api(ctx context.Context, out any, operation string, params ...string) error {
	args := []string{"api", operation}
	for _, p := range params {
		args = append(args, "--param", p)
	}
	data, err := o.run(ctx, args...)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// apiEvent is a message as an event: a person's prompt (the program's own "synthetic" messages, idle marks and the rest
// are other types and not events), or an assistant message that ends in its last text, or in the question tool that is
// still running (a box).
func apiEvent(m apiMessage) (Event, bool) {
	at := time.UnixMilli(m.Time.Created)
	switch m.Type {
	case "user":
		return Event{Prompt: true, Owner: m.Text != "" && !FromHC(m.Text), At: at, Text: m.Text}, true
	case "assistant":
		e := Event{At: at}
		for _, b := range m.Content {
			switch b.Type {
			case "text":
				e.Text, e.Box = b.Text, ""
			case "reasoning", "":
			default:
				e.Text, e.Box = "", ""
				if qs := b.State.Input.Questions; b.Name == "question" && b.State.Status == "running" && len(qs) > 0 {
					e.Box = qs[0].Question
				}
			}
		}
		return e, true
	}
	return Event{}, false
}
