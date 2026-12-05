package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// authKeyMaker makes one Tailscale auth key for one job: single-use (not reusable), ephemeral, pre-approved, tagged
// with tag, and expiring after life.
type authKeyMaker interface {
	NewKey(ctx context.Context, tag, description string, life time.Duration) (string, error)
}

// tailscaleAPI is the Tailscale control API with the pod OAuth client, which can mint keys for the pod tag only. The
// client's id and secret are read through creds at each call. Errors never carry a response body or a value.
type tailscaleAPI struct {
	base  string
	creds func() (id, secret string, err error)
	http  *http.Client
}

const defaultTailscaleAPI = "https://api.tailscale.com"

func (t *tailscaleAPI) NewKey(ctx context.Context, tag, description string, life time.Duration) (string, error) {
	id, secret, err := t.creds()
	if err != nil {
		return "", err
	}
	base := strings.TrimRight(t.base, "/")
	form := url.Values{"client_id": {id}, "client_secret": {secret}, "grant_type": {"client_credentials"}}
	var tok struct {
		AccessToken string `json:"access_token"`
	}
	if err := t.post(ctx, base+"/api/v2/oauth/token", "application/x-www-form-urlencoded", "", []byte(form.Encode()), &tok); err != nil {
		return "", fmt.Errorf("tailscale token: %w", err)
	}
	body, _ := json.Marshal(map[string]any{
		"description":   description,
		"expirySeconds": int64(life.Seconds()),
		"capabilities": map[string]any{"devices": map[string]any{"create": map[string]any{
			"reusable": false, "ephemeral": true, "preauthorized": true, "tags": []string{tag}}}},
	})
	var key struct {
		Key string `json:"key"`
	}
	if err := t.post(ctx, base+"/api/v2/tailnet/-/keys", "application/json", tok.AccessToken, body, &key); err != nil {
		return "", fmt.Errorf("tailscale key: %w", err)
	}
	if key.Key == "" {
		return "", errors.New("tailscale key: the reply has no key")
	}
	return key.Key, nil
}

func (t *tailscaleAPI) post(ctx context.Context, target, contentType, bearer string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return errors.New("bad address")
	}
	req.Header.Set("Content-Type", contentType)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := t.http.Do(req)
	if err != nil {
		return errors.New("no answer")
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("refused (%d)", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return errors.New("unreadable reply")
	}
	return nil
}
