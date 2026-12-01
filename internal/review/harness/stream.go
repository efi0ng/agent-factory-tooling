// Package harness reads what a headless harness prints: the model's usage from its JSON event stream, the line that
// says why it failed, and a running meter of the model's spend.
package harness

import (
	"encoding/json"
	"strings"
)

// Usage is one finished assistant message's tokens and the harness's own price for them.
type Usage struct {
	Input, Output int
	Cost          float64
}

type event struct {
	Type    string `json:"type"`
	Message *struct {
		Role  string `json:"role"`
		Usage *struct {
			Input      *int `json:"input"`
			Output     *int `json:"output"`
			CacheRead  int  `json:"cacheRead"`
			CacheWrite int  `json:"cacheWrite"`
			Cost       *struct {
				Total *float64 `json:"total"`
			} `json:"cost"`
		} `json:"usage"`
	} `json:"message"`
}

// UsageOf is the usage of one line of the stream when it ends an assistant message, else false. A message missing any
// field counts for none.
func UsageOf(line string) (Usage, bool) {
	var e event
	if json.Unmarshal([]byte(line), &e) != nil || e.Type != "message_end" || e.Message == nil || e.Message.Role != "assistant" {
		return Usage{}, false
	}
	u := e.Message.Usage
	if u == nil || u.Input == nil || u.Output == nil || u.Cost == nil || u.Cost.Total == nil {
		return Usage{}, false
	}
	return Usage{Input: *u.Input + u.CacheRead + u.CacheWrite, Output: *u.Output, Cost: *u.Cost.Total}, true
}

// FailureLine is the line that says why a command failed: the first line that starts with an error word (a warning
// after it is no cause), else the last line that is not a JSON event, else the last line, else "no output".
func FailureLine(out string) string {
	var lines []string
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, l)
		}
	}
	pick := ""
	for _, l := range lines {
		if strings.HasPrefix(l, "Error") || strings.HasPrefix(l, "npm error") || strings.HasPrefix(l, "npm ERR") {
			pick = l
			break
		}
	}
	for i := len(lines) - 1; pick == "" && i >= 0; i-- {
		if !strings.HasPrefix(lines[i], "{") {
			pick = lines[i]
		}
	}
	if pick == "" && len(lines) > 0 {
		pick = lines[len(lines)-1]
	}
	if pick == "" {
		pick = "no output"
	}
	if len(pick) > 300 {
		pick = pick[:300]
	}
	return pick
}
