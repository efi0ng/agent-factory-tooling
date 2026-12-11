package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou/relay"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
)

func podQuestion(title string) needsyou.Question {
	return needsyou.Question{Session: "s1", AgentKey: title, Title: title, Group: needsyou.GroupNow, Kind: needsyou.QuestionKind, AskedAt: time.Now()}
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
	if _, err := ownerClient.Answer(ctx, needsyou.AnswerIn{Source: "pod.j1", Session: q.Session, AgentKey: q.AgentKey, Rev: q.Rev, Text: "yes"}); err != nil {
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

// asRoot and asWork are who a session takes the caller of its socket to be: a test is neither.
func asRoot(net.Conn) (uint32, error) { return 0, nil }
func asWork(net.Conn) (uint32, error) { return 1000, nil }

// workSide is a pod's work user: a needs-you client whose every request is a line through the relay to the job's session.
// wrote holds everything the work user wrote to the relay.
func workSide(t *testing.T, a *app, openFile string) (client needsyou.Client, wrote *bytes.Buffer) {
	t.Helper()
	reqR, reqW := io.Pipe()
	repR, repW := io.Pipe()
	wrote = &bytes.Buffer{}
	t.Cleanup(func() { reqW.Close(); repW.Close() })
	job := a.jobFileOf()
	go relay.Serve(context.Background(), reqR, repW, func(_ context.Context, subject string, data []byte) ([]byte, error) {
		return a.forwardNeedsYou(job, openFile, subject, data)
	})
	return needsyou.Client{Conn: relay.New(repR, io.MultiWriter(reqW, wrote)), Kind: needsyou.KindPod, Name: "podj"}, wrote
}

// Claim 2 and the Done when: a pod's `needs-you sync` reaches the service only through its cistore session, which holds the
// token: a question and its answer go round (the open-file counts the list the service took), a list lands under the
// session's own job whatever subject the work user names, nothing but put, collect and confirm goes through, and a caller
// the session does not take for root is refused. The work user's side holds no token and writes none.
func TestAPodsNeedsYouRequestsGoThroughItsSessionWhichTakesThemFromRootOnly(t *testing.T) {
	e := newEnv(t)
	svcConn, owner := e.login(brokerconf.NeedsYouCred), e.login(brokerconf.OwnerCred)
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
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ownerClient := needsyou.Client{Conn: owner}

	e.peerUID = asRoot
	a, _, _ := e.reporter("podj", &countNet{})
	open := filepath.Join(shortDir(t), "needs.open")
	pod, wrote := workSide(t, a, open)
	if _, err := pod.Put(ctx, []needsyou.Question{podQuestion("Keep the rules?")}); err != nil {
		t.Fatalf("the list did not go through the session: %v", err)
	}
	if got, _ := os.ReadFile(open); strings.TrimSpace(string(got)) != "1" {
		t.Errorf("the guard's open-file holds %q, want 1", got)
	}
	sources, err := ownerClient.List(ctx)
	if err != nil || len(sources) != 1 || sources[0].Source != "pod.podj" || sources[0].Questions[0].Title != "Keep the rules?" {
		t.Fatalf("the owner's list: %+v %v", sources, err)
	}
	q := sources[0].Questions[0]
	if _, err := ownerClient.Answer(ctx, needsyou.AnswerIn{Source: "pod.podj", Session: q.Session, AgentKey: q.AgentKey, Rev: q.Rev, Text: "yes"}); err != nil {
		t.Fatal(err)
	}
	answers, err := pod.Collect(ctx)
	if err != nil || len(answers) != 1 || answers[0].Text != "yes" {
		t.Fatalf("the pod's answers: %+v %v", answers, err)
	}
	if err := pod.Confirm(ctx, answers[0].ID, true, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := (needsyou.Client{Conn: pod.Conn, Kind: needsyou.KindPod, Name: "other"}).Put(ctx, []needsyou.Question{podQuestion("As another")}); err != nil {
		t.Fatal(err)
	}
	sources, _ = ownerClient.List(ctx)
	if len(sources) != 1 || len(sources[0].Questions) != 1 || sources[0].Questions[0].Title != "As another" {
		t.Errorf("a list sent under another name did not land under the session's own job: %+v", sources)
	}

	// Nothing else goes through: not the owner's subjects, not another job's, not a report or the answers of a list.
	for _, subject := range []string{needsyou.SubjectList, needsyou.SubjectAnswer, "needsyou.pc.laptop.put", "needsyou.pod.podj.answer", "needsyou.pod.podj.x.y", "cistore.job.podj.report"} {
		raw, err := pod.Conn.RequestWithContext(ctx, subject, []byte(`{"v":1}`))
		if err == nil {
			t.Errorf("%s went through: %s", subject, raw.Data)
		}
	}

	// A session that does not take its caller for root refuses, and the list is not made.
	e.peerUID = asWork
	b, _, _ := e.reporter("podk", &countNet{})
	other, _ := workSide(t, b, "")
	if _, err := other.Put(ctx, []needsyou.Question{podQuestion("From the work user")}); err == nil || !strings.Contains(err.Error(), "root only") {
		t.Errorf("a caller that is not root: %v", err)
	}
	if sources, _ = ownerClient.List(ctx); len(sources) != 1 || sources[0].Source != "pod.podj" {
		t.Errorf("the list holds %+v", sources)
	}

	jf, err := readJobFile(a.jobFileOf())
	token := jf.Token
	if err != nil {
		t.Fatal(err)
	}
	if token == "" || bytes.Contains(wrote.Bytes(), []byte(token)) || bytes.Contains(wrote.Bytes(), []byte(jf.TSAuthKey)) {
		t.Errorf("the work user's side wrote the token, or there is none to find (%d bytes)", wrote.Len())
	}
}

// The command wiring: `cistore needs-you -- COMMAND` starts the command, answers the line it writes through the session,
// writes the reply on its input, and fails when the service answered nothing (`sync` exits 0 with the service out of reach).
func TestTheNeedsYouCommandAnswersTheLinesOfItsChildAndFailsWhenTheServiceAnsweredNone(t *testing.T) {
	e := newEnv(t)
	svcConn := e.login(brokerconf.NeedsYouCred)
	js, _ := jetstream.New(svcConn)
	svc, err := needsyou.Open(context.Background(), needsyou.Options{JS: js, Config: needsyou.Config{OutOfReachSeconds: 60, PodListHours: 12, AnswerHours: 12, ContextMaxChars: 100}})
	if err != nil {
		t.Fatal(err)
	}
	stop, err := svc.Serve(svcConn)
	if err != nil {
		t.Fatal(err)
	}
	e.peerUID = asRoot
	a, _, _ := e.reporter("podj", &countNet{})
	errs := &syncBuffer{}
	a.errs = errs
	// the child writes one collect request, reads the reply and prints it on its error output
	script := `printf '%s
' '{"subject":"needsyou.pod.podj.collect","data":{"v":2}}'; read -r reply; echo "reply=$reply" >&2`
	if code := a.run([]string{"needs-you", "--", "sh", "-c", script}); code != 0 || !strings.Contains(errs.String(), `"ok":true`) {
		t.Fatalf("exit %d: %s", code, errs.String())
	}
	stop() // the service goes away: the same child now gets no answer, and the command says so
	errs = &syncBuffer{}
	a.errs = errs
	if code := a.run([]string{"needs-you", "--", "sh", "-c", script}); code == 0 {
		t.Errorf("a run the service answered nothing of was good: %s", errs.String())
	}
}
