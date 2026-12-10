package main

import (
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/nats-io/nats.go"
)

// A report is a job's own state, sent about every every_s seconds, as one JSON object:
//
//	{"v":1,"kind":"dev","every_s":60,"body":{...}}
//
// serve reads v and kind only and passes the object on unread: the body is for whoever asks for the reports.
const (
	subjectJobReport = "cistore.job.*.report"
	subjectReports   = "cistore.reports"
	reportMax        = 8 * 1024
	reportLife       = 12 * time.Hour
)

type storedReport struct {
	kind string
	at   time.Time
	raw  json.RawMessage
}

// checkReport says why data is not a report, or "".
func checkReport(data []byte) (kind, why string) {
	if len(data) > reportMax {
		return "", "the report is over 8 KB"
	}
	var env struct {
		V    int    `json:"v"`
		Kind string `json:"kind"`
	}
	if !json.Valid(data) || json.Unmarshal(data, &env) != nil {
		return "", "the report is not a JSON object"
	}
	if env.V != 1 || env.Kind == "" {
		return "", `the report needs "v":1 and a kind`
	}
	return env.Kind, ""
}

// report keeps a job's last report. The job is the one in the subject, never one the body names: the broker lets a
// token's holder publish only its own subject, so this does not depend on serve's list of issued tokens, which a
// restart empties.
func (s *jobServer) report(msg *nats.Msg) {
	parts := strings.Split(msg.Subject, ".")
	if len(parts) != 4 || !validID(parts[2]) {
		s.respond(msg, refusal("not a job subject"))
		return
	}
	kind, why := checkReport(msg.Data)
	if why != "" {
		s.logf("report refused for job %q: %s", parts[2], why)
		s.respond(msg, refusal("%s", why))
		return
	}
	s.mu.Lock()
	s.pruneReports()
	s.reports[parts[2]] = storedReport{kind: kind, at: s.now(), raw: append(json.RawMessage(nil), msg.Data...)}
	s.mu.Unlock()
	s.respond(msg, reply{OK: true})
}

func (s *jobServer) pruneReports() {
	now := s.now()
	for id, r := range s.reports {
		if now.Sub(r.at) >= reportLife {
			delete(s.reports, id)
		}
	}
}

type reportedJob struct {
	Job       string          `json:"job"`
	Kind      string          `json:"kind"`
	ReceivedS int64           `json:"received_s"`
	Report    json.RawMessage `json:"report"`
}

type reportsReply struct {
	OK      bool          `json:"ok"`
	Error   string        `json:"error,omitempty"`
	Reports []reportedJob `json:"reports,omitempty"`
}

// listReports answers `{"v":1}` with the last report of every job, oldest job id first.
func (s *jobServer) listReports(msg *nats.Msg) {
	var req struct {
		V int `json:"v"`
	}
	if json.Unmarshal(msg.Data, &req) != nil || req.V != 1 {
		s.respond(msg, refusal(`ask with {"v":1}`))
		return
	}
	s.mu.Lock()
	s.pruneReports()
	now := s.now()
	out := reportsReply{OK: true}
	for id, r := range s.reports {
		out.Reports = append(out.Reports, reportedJob{Job: id, Kind: r.kind, ReceivedS: int64(now.Sub(r.at).Seconds()), Report: r.raw})
	}
	s.mu.Unlock()
	sort.Slice(out.Reports, func(i, j int) bool { return out.Reports[i].Job < out.Reports[j].Job })
	if msg.Reply == "" {
		return
	}
	data, _ := json.Marshal(out)
	msg.Respond(data)
}
