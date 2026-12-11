package needsyou_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
)

// rig is a real nats-server on brokerconf's config with the service on its own login, a clock moved by hand, and the
// owner's login (shared by every computer).
type rig struct {
	t     *testing.T
	srv   *server.Server
	dir   string
	clock *pooltest.Clock
	cfg   needsyou.Config
	owner *nats.Conn
	svc   *needsyou.Service // for what only a pod's token may send, which the owner's login cannot
	stop  func()
}

func login(t *testing.T, dir, file string) nats.Option {
	c, err := brokerconf.LoadCredentials(filepath.Join(dir, file))
	if err != nil {
		t.Fatal(err)
	}
	return nats.UserInfo(c.User, c.Password)
}

func newRig(t *testing.T) *rig {
	dir := t.TempDir()
	if err := brokerconf.Write(dir, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, dir: dir, clock: pooltest.NewClock(),
		cfg: needsyou.Config{OutOfReachSeconds: 180, PodListHours: 12, AnswerHours: 12, ContextMaxChars: 50}}
	r.srv = pooltest.Server(t, filepath.Join(dir, brokerconf.ConfigFile))
	r.owner = pooltest.Connect(t, r.srv, login(t, dir, brokerconf.OwnerCred))
	r.start()
	t.Cleanup(func() { r.stop() })
	return r
}

// start runs the service on its login and the bucket as it is; a restart is stop then start.
func (r *rig) start() {
	nc, err := nats.Connect(r.srv.ClientURL(), login(r.t, r.dir, brokerconf.NeedsYouCred))
	if err != nil {
		r.t.Fatal(err)
	}
	js, _ := jetstream.New(nc)
	svc, err := needsyou.Open(context.Background(), needsyou.Options{Config: r.cfg, JS: js, Now: r.clock.Now})
	if err != nil {
		r.t.Fatalf("the service could not open its bucket: %v", err)
	}
	r.svc = svc
	unserve, err := svc.Serve(nc)
	if err != nil {
		r.t.Fatal(err)
	}
	r.stop = func() { unserve(); nc.Close() }
}

func (r *rig) restart() {
	r.stop()
	r.start()
}

func (r *rig) computer(name string) needsyou.Client {
	return needsyou.Client{Conn: r.owner, Kind: needsyou.KindPC, Name: name}
}

func (r *rig) ownerClient() needsyou.Client { return needsyou.Client{Conn: r.owner} }

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func question(session, title, why string) needsyou.Question {
	return needsyou.Question{Session: session, AgentKey: title, Title: title, Issue: "VRL-1", Why: why, Group: needsyou.GroupNow,
		Kind: needsyou.QuestionKind, AskedAt: time.Date(2030, 1, 1, 11, 0, 0, 0, time.UTC),
		Options: []needsyou.Option{{Label: "Drop them", Detail: "both go", Recommended: true}, {Label: "Keep them"}}}
}

func find(t *testing.T, sources []needsyou.SourceView, source string) needsyou.SourceView {
	t.Helper()
	for _, s := range sources {
		if s.Source == source {
			return s
		}
	}
	t.Fatalf("no source %s in %d sources", source, len(sources))
	return needsyou.SourceView{}
}

func titles(v needsyou.SourceView) string {
	var out []string
	for _, q := range v.Questions {
		out = append(out, q.Title)
	}
	return strings.Join(out, ",")
}

// answerTo answers the open question with title of source, reading its revision from the list as the tab does.
func (r *rig) answerTo(source, title, text string) (needsyou.Reply, error) {
	r.t.Helper()
	sources, err := r.ownerClient().List(ctx(r.t))
	if err != nil {
		r.t.Fatal(err)
	}
	for _, q := range find(r.t, sources, source).Questions {
		if q.Title == title {
			return r.ownerClient().Answer(ctx(r.t), needsyou.AnswerIn{Source: source, Session: q.Session, AgentKey: q.AgentKey, Rev: q.Rev, Text: text})
		}
	}
	r.t.Fatalf("%s has no open question %q", source, title)
	return needsyou.Reply{}, nil
}
