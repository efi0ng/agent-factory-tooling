// Package jobtoken is the asking side of cistore's job tokens: connect to the broker with the driver login, ask serve for a
// token and a one-use Tailscale key for one job, and get back what a job's session needs. `cistore token` and `dev-pod up`
// both ask this way.
package jobtoken

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nats-io/nats.go"
)

// Subject is where serve answers token requests.
const Subject = "cistore.token.request"

// Limit is all the time Ask takes, connecting and asking.
const Limit = 10 * time.Second

// Request is one token request. TTLS 0 is the longest the broker allows.
type Request struct {
	Kind string `json:"kind"`
	Job  string `json:"job"`
	TTLS int64  `json:"ttl_s"`
}

// File is what a job's session reads: the token, its single-use Tailscale key and the broker's address (as the tailnet
// knows it). Nothing in it is ever printed or logged.
type File struct {
	Token     string `json:"token"`
	TSAuthKey string `json:"ts_auth_key"`
	Broker    string `json:"broker"`
}

type answer struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	Token     string `json:"token,omitempty"`
	TSAuthKey string `json:"ts_auth_key,omitempty"`
}

// Ask connects to url with the driver login and asks for the token. The errors are fixed lines: none holds the login, the
// token or the broker's own words beyond serve's refusal.
func Ask(ctx context.Context, url, user, password string, req Request) (File, error) {
	ctx, cancel := context.WithTimeout(ctx, Limit)
	defer cancel()
	nc, err := nats.Connect(url, nats.UserInfo(user, password), nats.Name("cistore-token"), nats.Timeout(Limit))
	if err != nil {
		return File{}, errors.New("token: the broker refused or did not answer the connection")
	}
	defer nc.Close()
	body, _ := json.Marshal(req)
	msg, err := nc.RequestWithContext(ctx, Subject, body)
	if err != nil {
		return File{}, errors.New("token: serve did not answer in time")
	}
	var r answer
	if json.Unmarshal(msg.Data, &r) != nil || (r.OK && (r.Token == "" || r.TSAuthKey == "")) {
		return File{}, errors.New("token: serve's answer is not usable")
	}
	if !r.OK {
		return File{}, errors.New("token: refused: " + r.Error)
	}
	return File{Token: r.Token, TSAuthKey: r.TSAuthKey, Broker: url}, nil
}
