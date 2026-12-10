package main

import (
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats.go"
)

// callout answers the broker's auth callout: a connection that carries a valid job token becomes a user of the jobs
// account that may publish cistore.job.<id>.> and subscribe _INBOX_<id>.> until the token expires. A token of a kind
// that only reports (no folder) may publish cistore.job.<id>.report and nothing else. Anything else is refused; the
// reason is never sent back (the broker only logs it, and a token's content is not worth guessing at).
func (s *jobServer) callout(msg *nats.Msg) {
	req, err := jwt.DecodeAuthorizationRequestClaims(string(msg.Data))
	if err != nil {
		return
	}
	answer := jwt.NewAuthorizationResponseClaims(req.UserNkey)
	answer.Audience = req.Server.ID
	c, err := verifyToken(s.pub, req.ConnectOptions.Token, s.now(), s.folderOf)
	if err == nil {
		user := jwt.NewUserClaims(req.UserNkey)
		user.Audience = jobsAccount
		user.Name = "job " + c.Job
		user.Expires = c.Exp
		if c.Folder == "" { // a kind that only reports gets no link and no written subject
			user.Pub.Allow.Add("cistore.job." + c.Job + ".report")
		} else {
			user.Pub.Allow.Add("cistore.job." + c.Job + ".>")
		}
		user.Sub.Allow.Add("_INBOX_" + c.Job + ".>")
		answer.Jwt, err = user.Encode(s.issuer)
	}
	if err != nil {
		answer.Error = "refused"
	}
	out, err := answer.Encode(s.issuer)
	if err != nil {
		return
	}
	msg.Respond([]byte(out))
}
