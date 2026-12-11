package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/brokerconf"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/pool/pooltest"
)

const testPodTag = "tag:example-pod"

// anySHA is a well-formed hash for a link or an event.
var anySHA = strings.Repeat("ab", 32)

// anyMD5 is a well-formed base64 MD5.
var anyMD5 = base64.StdEncoding.EncodeToString(make([]byte, 16))

// fakeTailscale is the part of the Tailscale API serve calls, on 127.0.0.1. It records what was asked for.
type fakeTailscale struct {
	*httptest.Server
	mu       sync.Mutex
	form     url.Values
	bearer   string
	requests []map[string]any
}

func newFakeTailscale(t *testing.T) *fakeTailscale {
	f := &fakeTailscale{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/api/v2/oauth/token":
			r.ParseForm()
			f.form = r.PostForm
			fmt.Fprint(w, `{"access_token":"fake-access"}`)
		case "/api/v2/tailnet/-/keys":
			f.bearer = r.Header.Get("Authorization")
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			f.requests = append(f.requests, body)
			fmt.Fprintf(w, `{"key":"tskey-fake-%d"}`, len(f.requests))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

// syncBuffer is a writer the service and the test can both use.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// testClock is serve's clock; the broker's own clock stays real, so tokens are short but not past.
type testClock struct {
	mu     sync.Mutex
	offset time.Duration
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return time.Now().Add(c.offset)
}

func (c *testClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.offset += d
}

// env is a real nats-server on brokerconf's config, `cistore serve` running against it with a fake bucket and a fake
// Tailscale API, and a driver connection.
type env struct {
	t       *testing.T
	srv     *server.Server
	s3      *fakeS3
	ts      *fakeTailscale
	clock   *testClock
	errs    *syncBuffer
	config  string
	secrets string
	broker  string // the folder of broker-config's files
	dir     string
	driver  *nats.Conn
	stop    func() // ends the running serve
	// peerUID, when set, is who a started session takes the caller of its socket to be (a test is not root).
	peerUID func(net.Conn) (uint32, error)
	environ []string // serve's environment
}

func newEnv(t *testing.T) *env {
	dir := t.TempDir()
	broker := filepath.Join(dir, "broker")
	if err := brokerconf.Write(broker, pool.Broker{Listen: "127.0.0.1:-1", StoreDir: filepath.Join(dir, "js")}, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, dir: dir, broker: broker, s3: newFakeS3(t), ts: newFakeTailscale(t), clock: &testClock{}, errs: &syncBuffer{}}
	e.srv = pooltest.Server(t, filepath.Join(broker, brokerconf.ConfigFile))
	slash := filepath.ToSlash
	e.config = filepath.Join(dir, "cistore.toml")
	write(t, e.config, fmt.Sprintf(`[keys]
endpoint = "EP"
bucket = "BK"
key_id = "KID"
secret = "SEC"
[broker]
url = %q
serve_credentials = %q
driver_credentials = %q
[serve]
issuer_seed_file = %q
folder_prefix = "ci-logs"
kinds = ["runs", "scheduled"]
report_kinds = ["dev"]
token_key_file = %q
pod_tag = %q
tailscale_api = %q
client_id = "TS_ID"
client_secret = "TS_SECRET"
`, e.srv.ClientURL(), slash(filepath.Join(broker, brokerconf.ServeCred)), slash(filepath.Join(broker, brokerconf.DriverCred)),
		slash(filepath.Join(broker, brokerconf.IssuerSeedFile)), slash(filepath.Join(dir, "token.key")), testPodTag, e.ts.URL))
	secrets := filepath.Join(dir, "secrets.env")
	e.secrets = secrets
	write(t, secrets, fmt.Sprintf("EP=%s\nBK=bkt\nKID=%s\nSEC=%s\nTS_ID=ts-client-id\nTS_SECRET=ts-client-secret\n", e.s3.URL, testKeyID, testSecret))

	e.startServe()
	t.Cleanup(func() { e.stop() })
	creds, err := brokerconf.LoadCredentials(filepath.Join(broker, brokerconf.DriverCred))
	if err != nil {
		t.Fatal(err)
	}
	e.driver = pooltest.Connect(t, e.srv, nats.UserInfo(creds.User, creds.Password))
	return e
}

// startServe runs `cistore serve` on the env's config; e.stop ends it.
func (e *env) startServe() {
	ready := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	a := &app{out: &syncBuffer{}, errs: e.errs, home: e.dir, now: e.clock.Now, environ: e.environ, recordsEvery: 20 * time.Millisecond, ready: func() { close(ready) }}
	go func() { done <- a.serveUntil(ctx, []string{"--config", e.config, "--secrets-file", e.secrets}) }()
	var once sync.Once
	e.stop = func() {
		once.Do(func() {
			cancel()
			if err := <-done; err != nil {
				e.t.Errorf("serve ended with %v", err)
			}
		})
	}
	select {
	case <-ready:
	case err := <-done:
		e.t.Fatalf("serve did not start: %v", err)
	case <-time.After(5 * time.Second):
		e.t.Fatal("serve did not start")
	}
}

// ask sends a request on subject and returns serve's reply.
func ask(t *testing.T, nc *nats.Conn, subject string, request any) reply {
	t.Helper()
	data, _ := json.Marshal(request)
	msg, err := nc.Request(subject, data, 5*time.Second)
	if err != nil {
		t.Fatalf("%s: %v", subject, err)
	}
	var r reply
	if err := json.Unmarshal(msg.Data, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func (e *env) token(kind, job string, ttlS int64) reply {
	e.t.Helper()
	return ask(e.t, e.driver, subjectTokenRequest, tokenRequest{Kind: kind, Job: job, TTLS: ttlS})
}

// jobConn connects as a job with token; permission errors the broker reports arrive on the returned channel.
func (e *env) jobConn(token, id string) (*nats.Conn, chan error, error) {
	perms := make(chan error, 10)
	nc, err := nats.Connect(e.srv.ClientURL(), nats.Token(token), nats.CustomInboxPrefix("_INBOX_"+id), nats.Timeout(5*time.Second),
		nats.ErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { perms <- err }))
	if err == nil {
		e.t.Cleanup(nc.Close)
	}
	return nc, perms, err
}

func (e *env) job(id string) (*nats.Conn, chan error) {
	e.t.Helper()
	r := e.token("runs", id, 0)
	if !r.OK {
		e.t.Fatalf("token for %s: %s", id, r.Error)
	}
	nc, perms, err := e.jobConn(r.Token, id)
	if err != nil {
		e.t.Fatalf("job %s cannot connect: %v", id, err)
	}
	return nc, perms
}

func decodeClaims(t *testing.T, token string) claims {
	head, _, _ := strings.Cut(token, ".")
	raw, err := b64.DecodeString(head)
	var c claims
	if err != nil || json.Unmarshal(raw, &c) != nil {
		t.Fatalf("token is not a claims token")
	}
	return c
}

// Claim: `cistore token` writes a token that holds the job id, kind and write folder and lives at most 12 h, and a
// single-use, ephemeral, pre-approved Tailscale key for the pod tag that expires with the token, to a 0600 file and
// to no output; a longer life is refused.
func TestTokenHoldsTheJobFolderForAtMost12hWithASingleUseTailscaleKey(t *testing.T) {
	e := newEnv(t)
	out := filepath.Join(t.TempDir(), "job.json")
	code, stdout, stderr := run(t, nil, "token", "--kind", "runs", "--job", "run-1", "--out", out, "--config", e.config,
		"--ttl", "2h")
	if code != 0 || stdout != "" || stderr != "" {
		t.Fatalf("token: %d %q %q", code, stdout, stderr)
	}
	var got map[string]string
	data, err := os.ReadFile(out)
	if err != nil || json.Unmarshal(data, &got) != nil || len(got) != 3 || got["broker"] != e.srv.ClientURL() {
		t.Fatalf("job file: %q %v", data, err)
	}
	if info, _ := os.Stat(out); info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
		t.Errorf("job file mode %v", info.Mode())
	}
	c := decodeClaims(t, got["token"])
	if c.Job != "run-1" || c.Kind != "runs" || c.Folder != "ci-logs/runs/run-1/" {
		t.Errorf("claims %+v", c)
	}
	if life := time.Until(time.Unix(c.Exp, 0)); life > 2*time.Hour || life < 2*time.Hour-time.Minute {
		t.Errorf("token life %v, asked 2h", life)
	}
	if len(e.ts.requests) != 1 {
		t.Fatalf("tailscale keys made: %d", len(e.ts.requests))
	}
	req := e.ts.requests[0]
	create := req["capabilities"].(map[string]any)["devices"].(map[string]any)["create"].(map[string]any)
	tags, _ := json.Marshal(create["tags"])
	if create["reusable"] != false || create["ephemeral"] != true || create["preauthorized"] != true || string(tags) != `["`+testPodTag+`"]` {
		t.Errorf("key capabilities %v", create)
	}
	if req["expirySeconds"] != float64(7200) || e.ts.bearer != "Bearer fake-access" || e.ts.form.Get("client_id") != "ts-client-id" ||
		e.ts.form.Get("client_secret") != "ts-client-secret" || got["ts_auth_key"] != "tskey-fake-1" {
		t.Errorf("key request %v bearer %q form %v key %q", req, e.ts.bearer, e.ts.form, got["ts_auth_key"])
	}
	if r := e.token("runs", "run-2", 0); !r.OK || time.Until(time.Unix(decodeClaims(t, r.Token).Exp, 0)) > 12*time.Hour {
		t.Errorf("default life: %+v", r)
	}
	if r := e.token("runs", "run-3", 12*3600+1); r.OK || r.Error == "" || r.Token != "" {
		t.Errorf("13 h token: %+v", r)
	}
}

// Claim: the callout lets a job with a valid token publish its own subjects and hear its own inbox only, and refuses
// a garbage, expired, foreign-signed, altered or missing token.
func TestCalloutGrantsOneJobAndRefusesBadTokens(t *testing.T) {
	e := newEnv(t)
	nc, perms := e.job("j1")
	if r := ask(t, nc, "cistore.job.j1.link", keyRequest{Key: "ci-logs/runs/j1/a.txt", SHA256: anySHA, MD5: anyMD5}); !r.OK {
		t.Fatalf("own link: %+v", r)
	}
	nc.Publish("cistore.job.j2.link", []byte("{}"))
	nc.Publish("cistore.token.request", []byte("{}"))
	nc.Subscribe("_INBOX_j2.>", func(*nats.Msg) {})
	nc.Subscribe("cistore.written.>", func(*nats.Msg) {})
	nc.Flush()
	for _, what := range []string{"publish to other job", "publish token request", "other inbox", "written"} {
		select {
		case err := <-perms:
			if !strings.Contains(strings.ToLower(err.Error()), "permissions violation") {
				t.Errorf("%s: %v", what, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s: not refused", what)
		}
	}

	good := e.token("runs", "j3", 60)
	if _, _, err := e.jobConn(good.Token, "j3"); err != nil {
		t.Fatalf("fresh token refused: %v", err)
	}
	e.clock.advance(61 * time.Second)
	_, otherKey, _ := ed25519.GenerateKey(rand.Reader)
	fresh := e.token("runs", "j4", 0)
	head, sig, _ := strings.Cut(fresh.Token, ".")
	altered, _ := json.Marshal(claims{Job: "j5", Kind: "runs", Folder: "ci-logs/runs/j5/", Exp: time.Now().Add(time.Hour).Unix()})
	for name, token := range map[string]string{
		"garbage":  "not-a-token",
		"expired":  good.Token,
		"foreign":  signToken(otherKey, claims{Job: "j4", Kind: "runs", Folder: "ci-logs/runs/j4/", Exp: time.Now().Add(time.Hour).Unix()}),
		"altered":  b64.EncodeToString(altered) + "." + sig,
		"no token": "",
	} {
		if _, _, err := e.jobConn(token, "j4"); err == nil {
			t.Errorf("%s: connected", name)
		}
	}
	if _, _, err := e.jobConn(head+"."+sig, "j4"); err != nil {
		t.Errorf("the untouched token is refused: %v", err)
	}
	if strings.Contains(e.errs.String(), good.Token) || strings.Contains(e.errs.String(), good.TSAuthKey) {
		t.Errorf("serve logged a value: %s", e.errs.String())
	}
}

// Claim: an id with *, > or . (or any character outside a-z, 0-9, -), a kind that is not served and a second token
// for an id are refused; an id never widens the grant.
func TestBadIdsAndKindsAndASecondTokenAreRefused(t *testing.T) {
	e := newEnv(t)
	for _, id := range []string{"a*", ">", "a.b", "a>", "A", "", "a b", "a/b", "a_b", strings.Repeat("a", 65), "*", "a.>"} {
		if r := e.token("runs", id, 0); r.OK || r.Token != "" || r.TSAuthKey != "" || r.Error == "" {
			t.Errorf("id %q: %+v", id, r)
		}
	}
	for _, kind := range []string{"", "other", "runs/x", "runs.x", "*", "RUNS"} {
		if r := e.token(kind, "ok-id", 0); r.OK {
			t.Errorf("kind %q: %+v", kind, r)
		}
	}
	if r := e.token("scheduled", "again", 0); !r.OK {
		t.Fatalf("first token: %+v", r)
	}
	if r := e.token("runs", "again", 0); r.OK {
		t.Errorf("second token for the same id: %+v", r)
	}
	if n := len(e.ts.requests); n != 1 {
		t.Errorf("tailscale keys made for refused requests: %d", n-1)
	}
}

// Claim: serve signs put links only for one object inside the job's own write folder, about 15 minutes each.
func TestLinksAreSignedOnlyInsideTheJobsFolder(t *testing.T) {
	e := newEnv(t)
	nc, _ := e.job("j1")
	good := ask(t, nc, "cistore.job.j1.link", keyRequest{Key: "ci-logs/runs/j1/out/a b.txt", SHA256: anySHA, MD5: anyMD5})
	link, err := url.Parse(good.URL)
	if err != nil || !good.OK || link.Query().Get("X-Amz-Expires") != "900" || !strings.HasSuffix(link.EscapedPath(), "/ci-logs/runs/j1/out/a%20b.txt") {
		t.Fatalf("link %+v %v", good, err)
	}
	for _, key := range []string{"ci-logs/runs/j2/result.json", "ci-logs/runs/j1/../j2/result.json", "ci-logs/runs/j1/%2e%2e/j2/result.json",
		"ci-logs/runs/j1/%2E%2E/x", "ci-logs/runs/j1/", "ci-logs/runs/j1", "/ci-logs/runs/j1/x", "ci-logs/runs/j1/a//b", "ci-logs/runs/j1/..",
		"ci-logs/runs/j1/a\\b", "ci-logs/scheduled/j1/x", "ci-logs/runs/j10/x", "other/x", ""} {
		r := ask(t, nc, "cistore.job.j1.link", keyRequest{Key: key, SHA256: anySHA, MD5: anyMD5})
		if r.OK || r.URL != "" || r.Error == "" || strings.ContainsAny(r.Error, "?\n") {
			t.Errorf("key %q: %+v", key, r)
		}
	}
	for _, bad := range []string{"", "short", strings.Repeat("AB", 32)} {
		if r := ask(t, nc, "cistore.job.j1.link", keyRequest{Key: "ci-logs/runs/j1/a.txt", SHA256: bad, MD5: anyMD5}); r.OK || r.URL != "" {
			t.Errorf("a link without a good sha256 (%q): %+v", bad, r)
		}
	}
	for _, bad := range []string{"", "short", "AAAA"} {
		if r := ask(t, nc, "cistore.job.j1.link", keyRequest{Key: "ci-logs/runs/j1/a.txt", SHA256: anySHA, MD5: bad}); r.OK || r.URL != "" {
			t.Errorf("a link without a good md5 (%q): %+v", bad, r)
		}
	}
	if len(e.s3.objects) != 0 {
		t.Errorf("serve wrote to the bucket")
	}
}

// Claim: serve relays a job's written event as cistore.written.<encoded key> only when the key is inside that job's
// own folder: another job's result.json hash is never relayed (it would let a forged result merge, Decision 7).
func TestWrittenIsRelayedOnlyForKeysInTheJobsOwnFolder(t *testing.T) {
	e := newEnv(t)
	nc, _ := e.job("j1")
	e.job("j2")
	events, err := e.driver.SubscribeSync("cistore.written.>")
	if err != nil {
		t.Fatal(err)
	}
	e.driver.Flush()
	sum := strings.Repeat("ab", 32)
	publish := func(key string) {
		data, _ := json.Marshal(writtenEvent{Key: key, SHA256: sum, Size: 7})
		nc.Publish("cistore.job.j1.written", data)
	}
	for _, key := range []string{"ci-logs/runs/j2/result.json", "ci-logs/runs/j1/../j2/result.json", "ci-logs/runs/j1/%2e%2e/j2/result.json",
		"ci-logs/runs/j1/x*", "ci-logs/runs/j1/x>", "ci-logs/runs/j1/"} {
		publish(key)
	}
	data, _ := json.Marshal(writtenEvent{Key: "ci-logs/runs/j1/result.json", SHA256: "short", Size: 7})
	nc.Publish("cistore.job.j1.written", data)
	publish("ci-logs/runs/j1/sub dir/result.json")
	publish("ci-logs/runs/j1/result.json")
	nc.Flush()
	want := map[string]string{
		"cistore.written.ci-logs.runs.j1.sub%20dir.result%2Ejson": "ci-logs/runs/j1/sub dir/result.json",
		"cistore.written.ci-logs.runs.j1.result%2Ejson":           "ci-logs/runs/j1/result.json",
	}
	for range want {
		msg, err := events.NextMsg(3 * time.Second)
		if err != nil {
			t.Fatalf("event missing: %v", err)
		}
		key, err := keyOfSubject(msg.Subject)
		var ev writtenEvent
		if want[msg.Subject] == "" || err != nil || key != want[msg.Subject] || json.Unmarshal(msg.Data, &ev) != nil || ev.Key != key || ev.SHA256 != sum || ev.Size != 7 {
			t.Fatalf("relayed %q %s: want %v", msg.Subject, msg.Data, want)
		}
	}
	if msg, err := events.NextMsg(300 * time.Millisecond); err == nil {
		t.Errorf("an event that should be refused was relayed: %s %s", msg.Subject, msg.Data)
	}
}
