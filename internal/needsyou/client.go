package needsyou

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/nats-io/nats.go"
)

// Conn is what a client needs of a broker connection: one request and its reply. *nats.Conn is one; a pod's work user has
// the relay's instead (package relay), which never holds the pod's token.
type Conn interface {
	RequestWithContext(ctx context.Context, subject string, data []byte) (*nats.Msg, error)
}

// Client calls the service over a broker connection. Kind and Name say which source its put, collect and confirm are
// for; the broker's rights for the login decide whether it may.
type Client struct {
	Conn       Conn
	Kind, Name string
}

func (c Client) call(ctx context.Context, subject string, in any) (Reply, error) {
	data, err := json.Marshal(in)
	if err != nil {
		return Reply{}, err
	}
	msg, err := c.Conn.RequestWithContext(ctx, subject, data)
	if err != nil {
		return Reply{}, fmt.Errorf("the needs-you service did not answer %s: %w", subject, err)
	}
	var reply Reply
	if err := json.Unmarshal(msg.Data, &reply); err != nil {
		return Reply{}, fmt.Errorf("the needs-you service's answer to %s is not a reply: %w", subject, err)
	}
	if !reply.OK {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

// Put sends the source's whole open list.
func (c Client) Put(ctx context.Context, questions []Question) (Reply, error) {
	return c.call(ctx, Subject(c.Kind, c.Name, OpPut), PutIn{V: ProtocolVersion, Questions: questions})
}

// Collect reads the answers waiting for the source.
func (c Client) Collect(ctx context.Context) ([]Answer, error) {
	r, err := c.call(ctx, Subject(c.Kind, c.Name, OpCollect), CollectIn{V: ProtocolVersion})
	return r.Answers, err
}

// Confirm says an answer was delivered, or, with delivered false, that it could not be and why.
func (c Client) Confirm(ctx context.Context, id string, delivered bool, reason string) error {
	_, err := c.call(ctx, Subject(c.Kind, c.Name, OpConfirm), ConfirmIn{V: ProtocolVersion, ID: id, Delivered: delivered, Reason: reason})
	return err
}

// List reads the merged list (the owner's login only).
func (c Client) List(ctx context.Context) ([]SourceView, error) {
	r, err := c.call(ctx, SubjectList, ListIn{V: ProtocolVersion})
	return r.Sources, err
}

// Answer answers one question (the owner's login only).
func (c Client) Answer(ctx context.Context, in AnswerIn) (Reply, error) {
	in.V = ProtocolVersion
	return c.call(ctx, SubjectAnswer, in)
}
