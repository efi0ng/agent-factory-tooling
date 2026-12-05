package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/nats-io/nats.go"
)

// tokenLimit is all the time `cistore token` takes, connecting and asking.
const tokenLimit = 10 * time.Second

// token asks serve for a job's token and Tailscale key and writes both to --out (mode 0600): never to stdout, stderr
// or a log.
func (a *app) token(args []string) error {
	fs, c := newFlags("token")
	kind := fs.String("kind", "", "")
	job := fs.String("job", "", "")
	out := fs.String("out", "", "")
	ttl := fs.Duration("ttl", 0, "")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	if *kind == "" || *job == "" || *out == "" {
		return usageErr("token: --kind, --job and --out are needed")
	}
	cfg, err := loadConfig(c.config)
	if err != nil {
		return err
	}
	if cfg.Broker.URL == "" {
		return usageErr("config: token needs [broker] url")
	}
	creds, err := a.readLogin(cfg.Broker.DriverCredentials)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), tokenLimit)
	defer cancel()
	nc, err := nats.Connect(cfg.Broker.URL, nats.UserInfo(creds.User, creds.Password), nats.Name("cistore-token"), nats.Timeout(tokenLimit))
	if err != nil {
		return errors.New("token: the broker refused or did not answer the connection")
	}
	defer nc.Close()
	body, _ := json.Marshal(tokenRequest{Kind: *kind, Job: *job, TTLS: int64(ttl.Seconds())})
	msg, err := nc.RequestWithContext(ctx, subjectTokenRequest, body)
	if err != nil {
		return errors.New("token: serve did not answer in time")
	}
	var r reply
	if json.Unmarshal(msg.Data, &r) != nil || (r.OK && (r.Token == "" || r.TSAuthKey == "")) {
		return errors.New("token: serve's answer is not usable")
	}
	if !r.OK {
		return errors.New("token: refused: " + r.Error)
	}
	data, _ := json.Marshal(jobFile{Token: r.Token, TSAuthKey: r.TSAuthKey, Broker: cfg.Broker.URL})
	if err := os.WriteFile(*out, data, 0o600); err != nil {
		return errors.New("token: cannot write " + *out)
	}
	return os.Chmod(*out, 0o600)
}
