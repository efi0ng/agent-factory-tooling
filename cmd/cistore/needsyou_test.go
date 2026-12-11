package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
)

func podQuestion(title string) needsyou.Question {
	return needsyou.Question{Session: "s1", Title: title, Group: needsyou.GroupNow, Kind: needsyou.QuestionKind, AskedAt: time.Now()}
}

// Claim 1 and the Done when's refusals: a pod's job token reaches its own list and its own answers and nothing of the
// owner's or of another pod's: its list lands under its own id whatever it sends, it can never send an answer or read the
// merged list, nor speak as another pod or as one of the owner's computers, and it collects only its own answers.
func TestAPodTokenReachesItsOwnListAndAnswersOnly(t *testing.T) {
	e := newEnv(t)
	login := func(file string) *nats.Conn {
		c, err := brokerconf.LoadCredentials(filepath.Join(e.broker, file))
		if err != nil {
			t.Fatal(err)
		}
		return pooltest.Connect(t, e.srv, nats.UserInfo(c.User, c.Password))
	}
	svcConn, owner := login(brokerconf.NeedsYouCred), login(brokerconf.OwnerCred)
	js, _ := jetstream.New(svcConn)
	svc, err := needsyou.Open(context.Background(), needsyou.Options{JS: js,
		Config: needsyou.Config{OutOfReachSeconds: 60, PodListHours: 12, AnswerHours: 12, ContextMaxChars: 100}})
	if err != nil {
		t.Fatal(err)
	}
	stop, err := svc.Serve(svcConn)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	j1, perms1 := e.job("j1")
	j2, _ := e.job("j2")
	pod1 := needsyou.Client{Conn: j1, Kind: needsyou.KindPod, Name: "j1"}
	pod2 := needsyou.Client{Conn: j2, Kind: needsyou.KindPod, Name: "j2"}
	if _, err := pod1.Put(ctx, []needsyou.Question{podQuestion("From one")}); err != nil {
		t.Fatalf("a pod could not send its list: %v", err)
	}
	if _, err := pod2.Put(ctx, []needsyou.Question{podQuestion("From two")}); err != nil {
		t.Fatal(err)
	}
	ownerClient := needsyou.Client{Conn: owner}
	sources, err := ownerClient.List(ctx)
	if err != nil || len(sources) != 2 || sources[0].Source != "pod.j1" || sources[0].Questions[0].Title != "From one" ||
		sources[1].Source != "pod.j2" || sources[1].Questions[0].Title != "From two" {
		t.Fatalf("the merged list: %+v %v", sources, err)
	}
	q := sources[0].Questions[0]
	if _, err := ownerClient.Answer(ctx, needsyou.AnswerIn{Source: "pod.j1", Session: q.Session, Title: q.Title, Rev: q.Rev, Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	if got, err := pod2.Collect(ctx); err != nil || len(got) != 0 {
		t.Errorf("pod j2 collected pod j1's answer: %+v %v", got, err)
	}
	if got, err := pod1.Collect(ctx); err != nil || len(got) != 1 || got[0].Text != "yes" {
		t.Errorf("pod j1's own answers: %+v %v", got, err)
	}

	// Everything else it might publish is refused by the broker, each with its own permissions violation.
	refused := []string{needsyou.SubjectAnswer, needsyou.SubjectList, needsyou.Subject("pod", "j2", needsyou.OpCollect),
		needsyou.Subject("pod", "j2", needsyou.OpPut), needsyou.Subject("pc", "laptop", needsyou.OpPut), "needsyou.pod.j1.x.y"}
	for _, subject := range refused {
		j1.Publish(subject, []byte(`{"v":1}`))
	}
	j1.Flush()
	for _, subject := range refused {
		select {
		case err := <-perms1:
			if !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
				t.Errorf("%s: %v", subject, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: not refused", subject)
		}
	}
	if sources, _ := ownerClient.List(ctx); len(sources) != 2 || sources[1].Questions[0].Title != "From two" {
		t.Errorf("pod j1 changed the lists: %+v", sources)
	}
}
