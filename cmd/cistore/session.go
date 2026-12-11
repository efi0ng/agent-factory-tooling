package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/nats-io/nats.go"

	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
)

// Client mode (Decision 19). The first put or put-dir of a job starts one session process; it joins the tailnet,
// connects to the broker with the job's token and serves every later call over a socket in a 0700 folder beside the
// job file, so only the user that owns the job file can use it. A session ends on `cistore end`, or when the token
// expires; it then removes its socket, its tailnet state and the job file.
const (
	connectLimit = 60 * time.Second // joining the tailnet and connecting to the broker
	spawnLimit   = 5 * time.Second  // the socket of a new session to appear
)

// network is how the session reaches the broker: the tailnet in production, a plain dialer in tests.
type network interface {
	Dial(ctx context.Context, network, address string) (net.Conn, error)
	Close() error
}

// joinFunc joins the tailnet as an ephemeral node with the job's one-use key and keeps its state in stateDir.
type joinFunc func(ctx context.Context, authKey, hostname, stateDir string) (network, error)

// sessionRequest and sessionReply are one JSON line each way on the socket.
type sessionRequest struct {
	Op      string          `json:"op"` // put | report | needsyou | end
	Key     string          `json:"key,omitempty"`
	File    string          `json:"file,omitempty"`
	Report  json.RawMessage `json:"report,omitempty"`
	NeedsOp string          `json:"needs_op,omitempty"` // needsyou: put | collect | confirm
	Body    json.RawMessage `json:"body,omitempty"`     // needsyou: the request's body
}

type sessionReply struct {
	OK    bool            `json:"ok"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"` // needsyou: the service's reply
}

type natsDialer struct {
	ctx context.Context
	net network
}

func (d natsDialer) Dial(network, address string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(d.ctx, connectLimit)
	defer cancel()
	return d.net.Dial(ctx, network, address)
}

type session struct {
	job string
	jf  jobFile
	exp time.Time
	// reportOnly: a pod's own reporter. Its one-use Tailscale key is spent by the first join, so a session that ends
	// because the broker was down could never start again; it keeps retrying the connection instead.
	reportOnly bool
	// peerUID is the user id of the process on the other end of a socket connection; the needs-you request is root's alone.
	peerUID  func(net.Conn) (uint32, error)
	dir      string
	jobPath  string
	join     joinFunc
	http     *http.Client
	ready    chan struct{} // closed when the start has finished, well or not
	startErr error
	nc       *nats.Conn
	net      network
	end      chan struct{}
	endOnce  sync.Once
}

// runSession is the `session` command: the process the first call starts.
func (a *app) runSession(ctx context.Context, jobPath string) error {
	jf, err := readJobFile(jobPath)
	if err != nil {
		return err
	}
	job, exp, reportOnly, err := jobOf(jf.Token)
	if err != nil {
		return err
	}
	join := a.join
	if join == nil {
		join = joinTailnet
	}
	peerUID := a.peerUID
	if peerUID == nil {
		peerUID = socketPeerUID
	}
	s := &session{job: job, jf: jf, exp: exp, dir: sessionDir(jobPath), jobPath: jobPath, join: join,
		reportOnly: reportOnly, peerUID: peerUID, http: &http.Client{}, ready: make(chan struct{}), end: make(chan struct{})}
	return s.serve(ctx)
}

func (s *session) serve(ctx context.Context) error {
	if c, err := net.DialTimeout("unix", s.dir+string(os.PathSeparator)+"s", time.Second); err == nil {
		c.Close() // another session is serving this job
		return nil
	}
	os.RemoveAll(s.dir)
	if err := os.Mkdir(s.dir, 0o700); err != nil {
		return errors.New("cannot make the session folder")
	}
	if err := os.Chmod(s.dir, 0o700); err != nil {
		return errors.New("cannot protect the session folder")
	}
	ln, err := net.Listen("unix", s.dir+string(os.PathSeparator)+"s")
	if err != nil {
		os.RemoveAll(s.dir)
		return errors.New("cannot listen on the session socket")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go s.start(ctx)
	go func() {
		select {
		case <-s.end:
		case <-time.After(time.Until(s.exp)): // the token's expiry is the hard stop
			s.endOnce.Do(func() { close(s.end) })
		case <-ctx.Done():
			s.endOnce.Do(func() { close(s.end) })
		}
		ln.Close()
	}()
	var wg sync.WaitGroup
	for {
		conn, err := ln.Accept()
		if err != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.handle(ctx, conn)
		}()
	}
	wg.Wait()
	cancel()
	<-s.ready
	if s.nc != nil {
		s.nc.Close()
	}
	if s.net != nil {
		s.net.Close()
	}
	if s.startErr == nil { // a session that never came up leaves the job file: the caller may try again
		os.Remove(s.jobPath)
	}
	os.RemoveAll(s.dir) // last: `cistore end` waits for the folder to go
	return nil
}

// start joins the tailnet and connects to the broker, within connectLimit in all.
func (s *session) start(ctx context.Context) {
	defer close(s.ready)
	joinCtx, cancel := context.WithTimeout(ctx, connectLimit)
	defer cancel()
	hostname := "cistore-" + s.job
	if len(hostname) > 63 {
		hostname = hostname[:63]
	}
	n, err := s.join(joinCtx, s.jf.TSAuthKey, hostname, s.dir+string(os.PathSeparator)+"ts")
	if err != nil {
		s.startErr = errors.New("could not join the tailnet in " + connectLimit.String())
		s.endSoon()
		return
	}
	s.net = n
	nc, err := nats.Connect(s.jf.Broker, jobConnectOptions(s.job, s.jf.Token, natsDialer{ctx, n}, s.reportOnly)...)
	if err != nil {
		s.startErr = errors.New("the broker refused or did not answer the connection")
		s.endSoon()
		return
	}
	s.nc = nc
}

// reconnectWait is how long a job's connection waits between attempts; a test shortens it.
var reconnectWait = 2 * time.Second

// jobConnectOptions are the options of a job session's connection, apart from the broker's address.
func jobConnectOptions(job, token string, dialer natsDialer, retryFirst bool) []nats.Option {
	return []nats.Option{nats.Token(token), nats.CustomInboxPrefix("_INBOX_" + job), nats.Name("cistore-job"),
		nats.SetCustomDialer(dialer), nats.Timeout(connectLimit), nats.MaxReconnects(-1), nats.ReconnectWait(reconnectWait),
		// A broker restart takes serve, which approves logins, down for some seconds: keep trying, never give up after two refusals.
		nats.IgnoreAuthErrorAbort(), nats.RetryOnFailedConnect(retryFirst)}
}

func (s *session) endSoon() { s.endOnce.Do(func() { close(s.end) }) }

func (s *session) handle(ctx context.Context, conn net.Conn) {
	defer conn.Close()
	var req sessionRequest
	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil || json.Unmarshal(line, &req) != nil {
		return
	}
	var rep sessionReply
	switch req.Op {
	case "end":
		rep.OK = true
		defer s.endSoon()
	case "put":
		<-s.ready
		if s.startErr != nil {
			rep.Error = s.startErr.Error()
			defer s.endSoon()
			break
		}
		callCtx, cancel := context.WithTimeout(ctx, callLimit)
		if err := s.put(callCtx, req.Key, req.File); err != nil {
			rep.Error = err.Error()
		} else {
			rep.OK = true
		}
		cancel()
	case "report":
		<-s.ready
		if s.startErr != nil {
			rep.Error = s.startErr.Error()
			defer s.endSoon()
			break
		}
		callCtx, cancel := context.WithTimeout(ctx, callLimit)
		if _, err := s.brokerCall(callCtx, "report", req.Report); err != nil {
			rep.Error = err.Error()
		} else {
			rep.OK = true
		}
		cancel()
	case "needsyou":
		s.needsYou(ctx, conn, req, &rep)
		if s.startErr != nil {
			defer s.endSoon()
		}
	default:
		rep.Error = "unknown request"
	}
	data, _ := json.Marshal(rep)
	conn.Write(append(data, '\n'))
}

// needsYouLimit is how long one needs-you call may take: the caller's `sync` allows 15 s for each and goes on without it.
const needsYouLimit = 20 * time.Second

// needsYou sends one needs-you request to the service under this job's own subject, whatever the caller names: the
// request is root's alone (the guard's relay), and only the three operations of a source go through, never a report, an
// upload or the owner's list and answers. The service's reply goes back as it is.
func (s *session) needsYou(ctx context.Context, conn net.Conn, req sessionRequest, rep *sessionReply) {
	if uid, err := s.peerUID(conn); err != nil || uid != 0 {
		rep.Error = "the needs-you request is for root only"
		return
	}
	switch req.NeedsOp {
	case needsyou.OpPut, needsyou.OpCollect, needsyou.OpConfirm:
	default:
		rep.Error = "unknown needs-you operation"
		return
	}
	<-s.ready
	if s.startErr != nil {
		rep.Error = s.startErr.Error()
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, needsYouLimit)
	defer cancel()
	msg, err := s.nc.RequestWithContext(callCtx, needsyou.Subject(needsyou.KindPod, s.job, req.NeedsOp), req.Body)
	if err != nil {
		rep.Error = "the needs-you service did not answer in time"
		return
	}
	rep.OK, rep.Data = true, msg.Data
}

// brokerCall asks the broker one question on this job's subject and returns its reply.
func (s *session) brokerCall(ctx context.Context, what string, body any) (reply, error) {
	var r reply
	data, _ := json.Marshal(body)
	msg, err := s.nc.RequestWithContext(ctx, "cistore.job."+s.job+"."+what, data)
	if err != nil {
		return r, errors.New("the broker did not answer the " + what + " request in time")
	}
	if json.Unmarshal(msg.Data, &r) != nil {
		return r, errors.New("the broker's answer is not usable")
	}
	if !r.OK {
		return r, errors.New("refused: " + r.Error)
	}
	return r, nil
}

// put uploads one file through a link serve signs for it, then announces it. The link is never printed or logged.
func (s *session) put(ctx context.Context, key, file string) error {
	f, err := openRegular(file)
	if err != nil {
		return err
	}
	defer f.Close()
	sha, err := f.sha256()
	if err != nil {
		return err
	}
	r, err := s.brokerCall(ctx, "link", keyRequest{Key: key, SHA256: sha, MD5: f.md5})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, r.URL, f)
	if err != nil {
		return errors.New("the link cannot be used")
	}
	req.ContentLength = f.size
	req.Header.Set("X-Amz-Meta-Sha256", sha) // both headers are signed into the link: the object is what the job declared
	req.Header.Set("Content-MD5", f.md5)
	resp, err := s.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("the upload took longer than %s", callLimit)
		}
		return errors.New("the upload failed: no answer")
	}
	resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("the upload was refused (%d)", resp.StatusCode)
	}
	if _, err := s.brokerCall(ctx, "written", writtenEvent{Key: key, SHA256: sha, Size: f.size}); err != nil {
		return errors.New("uploaded, but the written event failed: " + err.Error())
	}
	return nil
}
