// Package rest is one authenticated JSON call to a provider's API, shared by the provider clients. The key goes into
// the Authorization header and nowhere else, so no error can contain it.
package rest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	tries   = 4 // a provider may limit how often it is asked (429); it says how long to wait
	maxWait = 30 * time.Second
	defWait = 5 * time.Second
)

// Client calls one provider. Wait pauses between a limited call and its retry (a test replaces it).
type Client struct {
	Base    string
	Key     string
	Service string // for messages: "RunPod"
	HTTP    *http.Client
	Wait    func(ctx context.Context, d time.Duration) error
}

// New is a client with the usual timeout and a wait that follows the context.
func New(base, key, service string) *Client {
	return &Client{Base: base, Key: key, Service: service, HTTP: &http.Client{Timeout: time.Minute}, Wait: sleep}
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Do sends body (nil for none) and decodes the answer into out (nil to ignore it). Status is the HTTP code of the
// last answer, so a caller can tell "gone" (404) from a refusal.
func (c *Client) Do(ctx context.Context, method, path string, body, out any) (status int, err error) {
	var payload []byte
	if body != nil {
		if payload, err = json.Marshal(body); err != nil {
			return 0, err
		}
	}
	for attempt := 1; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, c.Base+path, bytes.NewReader(payload))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Authorization", "Bearer "+c.Key)
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return 0, fmt.Errorf("%s could not be reached (%s %s): %w", c.Service, method, path, cleanURL(err))
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if resp.StatusCode == http.StatusTooManyRequests && attempt < tries {
			wait := defWait
			if secs, err := strconv.ParseFloat(resp.Header.Get("Retry-After"), 64); err == nil {
				wait = min(maxWait, time.Duration(secs*float64(time.Second)))
			}
			if err := c.Wait(ctx, wait); err != nil {
				return resp.StatusCode, err
			}
			continue
		}
		if resp.StatusCode >= 300 {
			return resp.StatusCode, fmt.Errorf("%s refused %s %s: %d %s", c.Service, method, path, resp.StatusCode, snippet(raw))
		}
		if readErr != nil { // a body cut off (the caller's deadline) must not read as an empty answer
			return resp.StatusCode, fmt.Errorf("%s answered %s %s but the answer was cut off: %w", c.Service, method, path, readErr)
		}
		if out != nil {
			if len(raw) == 0 {
				return resp.StatusCode, fmt.Errorf("%s answered %s %s with nothing", c.Service, method, path)
			}
			if err := json.Unmarshal(raw, out); err != nil {
				return resp.StatusCode, fmt.Errorf("%s answered %s %s with something unreadable", c.Service, method, path)
			}
		}
		return resp.StatusCode, nil
	}
}

// cleanURL drops the URL a transport error repeats (a query could hold more than the path).
func cleanURL(err error) error {
	if ue, ok := err.(interface{ Unwrap() error }); ok && ue.Unwrap() != nil {
		return ue.Unwrap()
	}
	return err
}

func snippet(raw []byte) string {
	if len(raw) > 300 {
		raw = raw[:300]
	}
	return string(raw)
}
