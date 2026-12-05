package main

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// plainNet is the "tailnet" of a test: a plain dialer on 127.0.0.1.
type plainNet struct{}

func (plainNet) Dial(ctx context.Context, network, address string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, network, address)
}
func (plainNet) Close() error { return nil }

// shortDir is a folder with a short path: a unix socket's path is limited to about 100 bytes.
func shortDir(t *testing.T) string {
	t.Helper()
	root := filepath.Join(os.TempDir(), "opencode")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "cs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func md5of(text string) string {
	h := md5.Sum([]byte(text))
	return base64.StdEncoding.EncodeToString(h[:])
}

func sum(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

// Claim: with a job file named, put and put-dir upload through links serve signs and announce each object as written,
// two calls share one session (one join of the tailnet, one process started), no config or secrets file is read, a key
// outside the job's folder is refused in one line, and `end` removes the session's socket and the job file.
func TestClientPutGoesThroughLinksAndCallsShareOneSession(t *testing.T) {
	e := newEnv(t)
	dir := shortDir(t)
	tok := e.token("runs", "j1", 0)
	jobPath := filepath.Join(dir, "job.json")
	data, _ := json.Marshal(jobFile{Token: tok.Token, TSAuthKey: tok.TSAuthKey, Broker: e.srv.ClientURL()})
	write(t, jobPath, string(data))
	events, err := e.driver.SubscribeSync("cistore.written.>")
	if err != nil {
		t.Fatal(err)
	}
	e.driver.Flush()

	var joins, starts atomic.Int32
	join := func(_ context.Context, authKey, hostname, _ string) (network, error) {
		joins.Add(1)
		if authKey != tok.TSAuthKey || hostname != "cistore-j1" {
			t.Errorf("join with key ok=%v host %q", authKey == tok.TSAuthKey, hostname)
		}
		return plainNet{}, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	a := &app{out: &syncBuffer{}, errs: &syncBuffer{}, home: dir, environ: []string{jobFileEnv + "=" + jobPath}, join: join,
		startSession: func(p string) error {
			starts.Add(1)
			go func() { ended <- (&app{join: join}).runSession(ctx, p) }()
			return nil
		}}

	folder := filepath.Join(dir, "out")
	write(t, filepath.Join(dir, "a.txt"), "alpha")
	os.MkdirAll(filepath.Join(folder, "sub"), 0o755)
	write(t, filepath.Join(folder, "b.txt"), "beta")
	write(t, filepath.Join(folder, "sub", "c.txt"), "gamma")
	if code := a.run([]string{"put", "ci-logs/runs/j1/a.txt", filepath.Join(dir, "a.txt")}); code != 0 {
		t.Fatalf("put: %d %s", code, a.errs.(*syncBuffer))
	}
	if code := a.run([]string{"put-dir", "ci-logs/runs/j1/out", folder}); code != 0 {
		t.Fatalf("put-dir: %d %s", code, a.errs.(*syncBuffer))
	}
	if starts.Load() != 1 || joins.Load() != 1 {
		t.Errorf("sessions started %d, tailnet joins %d; want 1 and 1", starts.Load(), joins.Load())
	}
	want := map[string]string{"ci-logs/runs/j1/a.txt": "alpha", "ci-logs/runs/j1/out/b.txt": "beta", "ci-logs/runs/j1/out/sub/c.txt": "gamma"}
	for key, text := range want {
		if o := e.s3.objects[key]; string(o.data) != text || o.meta != sum(text) {
			t.Errorf("%s: stored %q meta %q", key, o.data, o.meta)
		}
	}
	for range want {
		msg, err := events.NextMsg(3 * time.Second)
		var ev writtenEvent
		key, _ := keyOfSubject(msg.Subject)
		if err != nil || json.Unmarshal(msg.Data, &ev) != nil || ev.Key != key || want[key] == "" || ev.SHA256 != sum(want[key]) || ev.Size != int64(len(want[key])) {
			t.Fatalf("written event %v %q %s", err, msg.Subject, msg.Data)
		}
	}
	if a.errs.(*syncBuffer).String() != "" {
		t.Errorf("stderr: %s", a.errs.(*syncBuffer))
	}

	a.errs = &syncBuffer{}
	code := a.run([]string{"put", "ci-logs/runs/j2/x.txt", filepath.Join(dir, "a.txt")})
	msg := a.errs.(*syncBuffer).String()
	if code != 1 || strings.Count(strings.TrimSpace(msg), "\n") != 0 || !strings.Contains(msg, "refused") || strings.ContainsAny(msg, "?") || strings.Contains(msg, tok.Token) {
		t.Errorf("a key outside the folder: %d %q", code, msg)
	}

	// The hash is signed into the link: another header value, or none, is refused; the declared one is accepted.
	nc9, _ := e.job("j9")
	link := ask(t, nc9, "cistore.job.j9.link", keyRequest{Key: "ci-logs/runs/j9/x.txt", SHA256: sum("right"), MD5: md5of("right")})
	upload := func(header, md5 string) int {
		req, _ := http.NewRequest(http.MethodPut, link.URL, strings.NewReader("right"))
		if header != "" {
			req.Header.Set("X-Amz-Meta-Sha256", header)
		}
		req.Header.Set("Content-MD5", md5)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal("upload failed")
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if codes := [4]int{upload(sum("other"), md5of("right")), upload("", md5of("right")), upload(sum("right"), md5of("other")), upload(sum("right"), md5of("right"))}; codes != [4]int{403, 403, 403, 200} {
		t.Errorf("link used with another sha header, none, another md5, the declared ones: %v; want 403 403 403 200", codes)
	}

	if code := a.run([]string{"end"}); code != 0 {
		t.Fatalf("end: %d %s", code, a.errs.(*syncBuffer))
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Errorf("session ended with %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the session did not end")
	}
	for _, p := range []string{jobPath, sessionDir(jobPath)} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("%s is still there after end", p)
		}
	}
}

// proxy is a TCP forwarder that a test can cut and restore, so a client's connection is lost for real.
type proxy struct {
	ln     net.Listener
	target string
	mu     sync.Mutex
	down   bool
	conns  []net.Conn
}

func newProxy(t *testing.T, target string) *proxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{ln: ln, target: strings.TrimPrefix(target, "nats://")}
	t.Cleanup(func() { ln.Close(); p.cut() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			down := p.down
			p.mu.Unlock()
			up, err := net.Dial("tcp", p.target)
			if down || err != nil {
				c.Close()
				continue
			}
			p.mu.Lock()
			p.conns = append(p.conns, c, up)
			p.mu.Unlock()
			go func() { io.Copy(up, c); up.Close() }()
			go func() { io.Copy(c, up); c.Close() }()
		}
	}()
	return p
}

func (p *proxy) cut() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = true
	for _, c := range p.conns {
		c.Close()
	}
	p.conns = nil
}

func (p *proxy) restore() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.down = false
}

// Claim: `wait` prints the hash of the event serve relayed for a write made before it subscribed (serve's record), for
// one that arrives while it waits, and for one made while its connection was down (asked again after the reconnect);
// an object with a header but no event is `stored`, never `event`.
func TestWaitCatchesAnEarlyWriteALiveEventAndAWriteAcrossAReconnect(t *testing.T) {
	e := newEnv(t)
	nc, _ := e.job("j1")
	relayed, err := e.driver.SubscribeSync("cistore.written.>")
	if err != nil {
		t.Fatal(err)
	}
	e.driver.Flush()
	heads := make(chan struct{}, 10)
	e.s3.mu.Lock()
	e.s3.onHead = func() { heads <- struct{}{} }
	e.s3.mu.Unlock()
	announce := func(key, sha string) {
		data, _ := json.Marshal(writtenEvent{Key: key, SHA256: sha, Size: 1})
		nc.Publish("cistore.job.j1.written", data)
		nc.Flush()
		if _, err := relayed.NextMsg(3 * time.Second); err != nil {
			t.Fatalf("serve did not relay: %v", err)
		}
	}
	seed := func(key, text string) string {
		e.s3.mu.Lock()
		defer e.s3.mu.Unlock()
		return e.s3.seed(key, text)
	}
	waitFor := func(config, key string) chan string {
		out := make(chan string, 1)
		go func() {
			code, stdout, stderr := run(t, nil, "wait", key, "--timeout", "8", "--config", config, "--secrets-file", e.secrets)
			out <- strings.TrimSpace(stdout) + "|" + stderr + "|" + map[bool]string{true: "ok", false: "exit"}[code == 0]
		}()
		return out
	}
	expect := func(got chan string, want string) {
		t.Helper()
		select {
		case g := <-got:
			if g != want+"||ok" {
				t.Errorf("wait printed %q, want %q", g, want)
			}
		case <-time.After(6 * time.Second):
			t.Fatalf("wait gave no result; want %q", want)
		}
	}

	early := "ci-logs/runs/j1/early.json"
	sha := seed(early, "early")
	announce(early, sha) // before the wait subscribes
	expect(waitFor(e.config, early), "event "+sha)

	drain := func() {
		for len(heads) > 0 {
			<-heads
		}
	}
	drain()
	live := "ci-logs/runs/j1/live.json"
	got := waitFor(e.config, live)
	<-heads // subscribed, and the bucket checked once
	liveSHA := sum("live")
	announce(live, liveSHA)
	expect(got, "event "+liveSHA)

	p := newProxy(t, e.srv.ClientURL())
	cfg, _ := os.ReadFile(e.config)
	viaProxy := filepath.Join(shortDir(t), "cistore.toml")
	write(t, viaProxy, strings.ReplaceAll(string(cfg), e.srv.ClientURL(), "nats://"+p.ln.Addr().String()))
	across := "ci-logs/runs/j1/across.json"
	drain()
	got = waitFor(viaProxy, across)
	<-heads
	p.cut()
	acrossSHA := seed(across, "across")
	announce(across, acrossSHA) // lost: the waiter's connection is down
	p.restore()
	expect(got, "event "+acrossSHA)

	forged := "ci-logs/runs/j1/forged.json" // written with the bucket key: no job announced it
	forgedSHA := seed(forged, "forged")
	expect(waitFor(e.config, forged), "stored "+forgedSHA)
}
