package local

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// apiPage is how many messages one call of the API returns at most (its own ceiling is 200).
const apiPage = 200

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
	ID   string `json:"id"`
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
// service is asked about first, with `service status` (a URL when it runs, "stopped" when not). A read is the status, the
// list and, once the session is known, one call for its newest page of messages (about 0.2 s each); none without an
// OpenCode terminal.
func (o *OpenCode) readAPI(ctx context.Context, t Terminal, peers []Terminal) (Record, error) {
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
	events, err := o.sessionEvents(ctx, latest.ID)
	if err != nil {
		return Record{}, err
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
		return Event{Prompt: true, At: at, Text: m.Text}, true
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

// apiEntry is the event of one message, with the message's id to find it again.
type apiEntry struct {
	ID    string
	Event Event
}

// sessionEvents is the whole record of a session. A message older than the newest page does not change, so what was read
// of it stays in memory (a watch runs for days) and each read asks for the newest page only; the older pages are read
// back only for a session not seen before, or one that moved on by more than a page since the last read. A restart
// forgets them and reads the session whole once.
func (o *OpenCode) sessionEvents(ctx context.Context, id string) ([]Event, error) {
	page, next, err := o.messagePage(ctx, id, "")
	if err != nil {
		return nil, err
	}
	o.mu.Lock()
	known := o.seen[id]
	o.mu.Unlock()
	entries, ok := extendEntries(known, page)
	for cursor := next; !ok && cursor != ""; {
		var older []apiEntry
		if older, cursor, err = o.messagePage(ctx, id, cursor); err != nil {
			return nil, err
		}
		entries = append(older, entries...)
	}
	o.mu.Lock()
	if o.seen == nil {
		o.seen = map[string][]apiEntry{}
	}
	o.seen[id] = entries
	o.mu.Unlock()
	events := make([]Event, len(entries))
	for i, e := range entries {
		events[i] = e.Event
	}
	return events, nil
}

// extendEntries puts the newest page after what was read before it, replacing what the page reads again. ok is false when
// the page does not reach back to the last message read: the messages between are still to read.
func extendEntries(known, page []apiEntry) ([]apiEntry, bool) {
	if len(known) == 0 {
		return page, false
	}
	inPage := map[string]bool{}
	for _, e := range page {
		inPage[e.ID] = true
	}
	if e := known[len(known)-1]; e.ID == "" || !inPage[e.ID] {
		return page, false
	}
	keep := 0
	for keep < len(known) && !inPage[known[keep].ID] {
		keep++
	}
	return append(slices.Clone(known[:keep]), page...), true
}

// messagePage reads one page of a session's messages, newest first from cursor "" and then each older one by the cursor the
// last returned (empty at the oldest), and gives their events oldest first.
func (o *OpenCode) messagePage(ctx context.Context, id, cursor string) (entries []apiEntry, next string, err error) {
	args := []string{"sessionID=" + id, fmt.Sprint("limit=", apiPage), "order=desc"}
	if cursor != "" {
		args = []string{"sessionID=" + id, fmt.Sprint("limit=", apiPage), "cursor=" + cursor}
	}
	var page struct {
		Data   []apiMessage `json:"data"`
		Cursor struct {
			Next string `json:"next"`
		} `json:"cursor"`
	}
	if err := o.api(ctx, &page, "session.message.list", args...); err != nil {
		return nil, "", err
	}
	for i := len(page.Data) - 1; i >= 0; i-- {
		if e, ok := apiEvent(page.Data[i]); ok {
			entries = append(entries, apiEntry{ID: page.Data[i].ID, Event: e})
		}
	}
	if len(page.Data) < apiPage {
		return entries, "", nil
	}
	return entries, page.Cursor.Next, nil
}
