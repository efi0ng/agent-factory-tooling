package main

import (
	"context"
	"crypto/ed25519"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"

	"github.com/efi0ng/agent-factory-tooling/internal/jobtoken"
	"github.com/efi0ng/agent-factory-tooling/internal/s3"
	"github.com/efi0ng/agent-factory-tooling/internal/secretfile"
)

// linkLife is how long a put link lives.
const linkLife = 15 * time.Minute

// jobsAccount is the broker account job users are put in (brokerconf.JobsAccount).
const jobsAccount = "CISTORE_JOBS"

// bucketAPI is the part of the bucket serve uses.
type bucketAPI interface {
	List(ctx context.Context, prefix string) ([]s3.Object, error)
	Presign(method, key string, ttl time.Duration, signed map[string]string) string
	Head(ctx context.Context, key string) (s3.Object, error)
	Put(ctx context.Context, key string, body io.Reader, size int64, sha, md5 string) error
}

// jobServer answers token requests and the jobs' link and written subjects, and the broker's auth callout. State
// is in memory only, except the token-signing key, which may rest in a file so a restart keeps every live token good.
type jobServer struct {
	nc          *nats.Conn
	prefix      string // folder prefix, no trailing "/"
	kinds       map[string]bool
	reportKinds map[string]bool // kinds that only report: no folder, no upload link
	tag         string
	issuer      nkeys.KeyPair
	pub         ed25519.PublicKey
	priv        ed25519.PrivateKey
	bucket      func() (bucketAPI, error) // reads the bucket key from the secrets files at each call
	keys        authKeyMaker
	now         func() time.Time
	logf        func(format string, args ...any)
	mu          sync.Mutex
	issued      map[string]issuedJob
	events      map[string]recordedEvent // the last written event relayed for each key (Decision 7); lost with a restart
	reports     map[string]storedReport  // the last report of each job; lost with a restart
}

type issuedJob struct {
	folder string
	at     time.Time
	exp    time.Time
}

// newJobServer serves kinds with a folder each and reportKinds that only report; priv signs the tokens.
func newJobServer(nc *nats.Conn, issuer nkeys.KeyPair, prefix string, kinds, reportKinds []string, tag string, priv ed25519.PrivateKey, bucket func() (bucketAPI, error), keys authKeyMaker) *jobServer {
	s := &jobServer{nc: nc, prefix: strings.Trim(prefix, "/"), kinds: map[string]bool{}, reportKinds: map[string]bool{}, tag: tag, issuer: issuer,
		pub: priv.Public().(ed25519.PublicKey), priv: priv, bucket: bucket, keys: keys, now: time.Now, logf: func(string, ...any) {},
		issued: map[string]issuedJob{}, events: map[string]recordedEvent{}, reports: map[string]storedReport{}}
	for _, k := range kinds {
		s.kinds[k] = true
	}
	for _, k := range reportKinds {
		s.reportKinds[k] = true
	}
	return s
}

// folderOf is the write folder of a job; "" for a kind that only reports.
func (s *jobServer) folderOf(kind, id string) (string, bool) {
	if !validID(id) {
		return "", false
	}
	if s.reportKinds[kind] {
		return "", true
	}
	if !s.kinds[kind] {
		return "", false
	}
	return s.prefix + "/" + kind + "/" + id + "/", true
}

// start subscribes to everything serve answers.
func (s *jobServer) start() error {
	for subject, handler := range map[string]nats.MsgHandler{
		subjectCallout: s.callout, subjectTokenRequest: s.tokenRequest, subjectJobLink: s.link, subjectJobWritten: s.written, subjectLookup: s.lookup,
		subjectJobReport: s.report, subjectReports: s.listReports,
	} {
		if _, err := s.nc.Subscribe(subject, handler); err != nil {
			return err
		}
	}
	return s.nc.Flush()
}

// reply is the answer to a token request, a link request or a written event.
type reply struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	Token     string `json:"token,omitempty"`
	TSAuthKey string `json:"ts_auth_key,omitempty"`
	URL       string `json:"url,omitempty"`
	SHA256    string `json:"sha256,omitempty"` // a lookup: the event's hash
	Size      int64  `json:"size,omitempty"`
}

func refusal(format string, args ...any) reply { return reply{Error: fmt.Sprintf(format, args...)} }

func (s *jobServer) respond(msg *nats.Msg, r reply) {
	if msg.Reply == "" {
		return
	}
	data, _ := json.Marshal(r)
	msg.Respond(data)
}

type tokenRequest = jobtoken.Request

func (s *jobServer) tokenRequest(msg *nats.Msg) {
	var req tokenRequest
	if json.Unmarshal(msg.Data, &req) != nil {
		s.respond(msg, refusal("the request is not JSON"))
		return
	}
	r := s.issue(req)
	if !r.OK {
		s.logf("token refused: %s", r.Error)
	}
	s.respond(msg, r)
}

// issue makes the job's token and Tailscale key, or says why not (Decisions 5, 19, 20).
func (s *jobServer) issue(req tokenRequest) reply {
	folder, ok := s.folderOf(req.Kind, req.Job)
	switch {
	case !validID(req.Job):
		return refusal("the job id may only hold a-z, 0-9 and - (1 to 64 characters)")
	case !ok:
		return refusal("the kind is not one this broker serves")
	case req.TTLS < 0 || time.Duration(req.TTLS)*time.Second > maxTokenLife:
		return refusal("the token's life is at most %s", maxTokenLife)
	}
	life := time.Duration(req.TTLS) * time.Second
	if life == 0 {
		life = maxTokenLife
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for id, j := range s.issued {
		if now.Sub(j.at) >= maxTokenLife {
			delete(s.issued, id)
		}
	}
	if _, again := s.issued[req.Job]; again {
		return refusal("a token for this job id was issued in the last %s", maxTokenLife)
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	if folder != "" {
		bucket, err := s.bucket()
		if err != nil {
			return refusal("the bucket is not reachable: %v", err)
		}
		objects, err := bucket.List(ctx, folder)
		if err != nil {
			return refusal("the job's folder cannot be checked")
		}
		if len(objects) > 0 {
			return refusal("the job's folder already holds objects")
		}
	}
	key, err := s.keys.NewKey(ctx, s.tag, "cistore job "+req.Job, life)
	if err != nil {
		return refusal("no Tailscale key: %v", err)
	}
	exp := now.Add(life)
	s.issued[req.Job] = issuedJob{folder: folder, at: now, exp: exp}
	token := signToken(s.priv, claims{Job: req.Job, Kind: req.Kind, Folder: folder, Exp: exp.Unix()})
	return reply{OK: true, Token: token, TSAuthKey: key}
}

// jobOf is the live job a cistore.job.<id>.<what> subject belongs to.
func (s *jobServer) jobOf(subject string) (id string, j issuedJob, why string) {
	parts := strings.Split(subject, ".")
	if len(parts) != 4 || !validID(parts[2]) {
		return "", j, "not a job subject"
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.issued[parts[2]]
	if !ok || !s.now().Before(j.exp) {
		return "", j, "no live token for this job"
	}
	if j.folder == "" {
		return "", j, "this job only reports"
	}
	return parts[2], j, ""
}

type keyRequest struct {
	Key    string `json:"key"`
	SHA256 string `json:"sha256,omitempty"` // a link request: the hash of the file, signed into the link
	MD5    string `json:"md5,omitempty"`    // ... and its base64 MD5, signed in as Content-MD5 (Object Lock needs it)
}

// link signs a put link for one object inside the job's folder.
func (s *jobServer) link(msg *nats.Msg) {
	id, j, why := s.jobOf(msg.Subject)
	var req keyRequest
	switch {
	case why != "":
	case json.Unmarshal(msg.Data, &req) != nil:
		why = "the request is not JSON"
	default:
		if why = validKey(j.folder, req.Key); why == "" && !validSHA256(req.SHA256) {
			why = "the request needs the file's sha256"
		} else if why == "" && !validMD5(req.MD5) {
			why = "the request needs the file's base64 md5"
		}
	}
	if why == "" {
		bucket, err := s.bucket()
		if err != nil {
			why = "the bucket is not reachable"
		} else {
			s.respond(msg, reply{OK: true, URL: bucket.Presign("PUT", req.Key, linkLife, map[string]string{"x-amz-meta-sha256": req.SHA256, "content-md5": req.MD5})})
			return
		}
	}
	s.logf("link refused for job %q: %s", id, why)
	s.respond(msg, refusal("%s", why))
}

type writtenEvent struct {
	Key    string `json:"key"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// recordedEvent is the last event relayed for a key.
type recordedEvent struct {
	ev writtenEvent
	at time.Time
}

// record keeps the event for lookups, dropping what is older than a token can live.
func (s *jobServer) record(ev writtenEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneEvents()
	s.events[ev.Key] = recordedEvent{ev, s.now()}
}

func (s *jobServer) pruneEvents() {
	now := s.now()
	for k, r := range s.events {
		if now.Sub(r.at) >= maxTokenLife {
			delete(s.events, k)
		}
	}
}

// lookup answers a driver: the last event relayed for a key, or "none". A driver that missed the live event
// (it was not subscribed yet, or its connection was down) takes its hash from here, never from the bucket.
func (s *jobServer) lookup(msg *nats.Msg) {
	var req keyRequest
	if json.Unmarshal(msg.Data, &req) != nil {
		s.respond(msg, refusal("the request is not JSON"))
		return
	}
	s.mu.Lock()
	s.pruneEvents()
	r, ok := s.events[req.Key]
	s.mu.Unlock()
	if !ok {
		s.respond(msg, refusal("none"))
		return
	}
	s.respond(msg, reply{OK: true, SHA256: r.ev.SHA256, Size: r.ev.Size})
}

// written relays a job's announcement of a stored object to the drivers, only for a key in that job's own folder:
// the daemon trusts a relayed hash for a lost-connection result (Decision 7).
func (s *jobServer) written(msg *nats.Msg) {
	id, j, why := s.jobOf(msg.Subject)
	var ev writtenEvent
	switch {
	case why != "":
	case json.Unmarshal(msg.Data, &ev) != nil:
		why = "the event is not JSON"
	case !validSHA256(ev.SHA256) || ev.Size < 0:
		why = "the event needs a sha256 and a size"
	default:
		why = validKey(j.folder, ev.Key)
	}
	if why != "" {
		s.logf("written refused for job %q: %s", id, why)
		s.respond(msg, refusal("%s", why))
		return
	}
	s.record(ev)
	data, _ := json.Marshal(ev)
	if err := s.nc.Publish(writtenSubject(ev.Key), data); err != nil {
		s.respond(msg, refusal("not relayed"))
		return
	}
	s.respond(msg, reply{OK: true})
}

// validMD5 is the base64 of 16 bytes.
func validMD5(s string) bool {
	raw, err := base64.StdEncoding.DecodeString(s)
	return err == nil && len(raw) == md5.Size
}

func validSHA256(h string) bool {
	if len(h) != 64 {
		return false
	}
	for _, c := range h {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// login is a broker credentials file as pod-pool broker-config writes it.
type login struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

func (a *app) readLogin(configured string) (login, error) {
	var l login
	if configured == "" {
		return l, usageErr("config: [broker] credentials file is not set")
	}
	paths := secretfile.Paths(configured, a.environ, a.home)
	data, err := os.ReadFile(paths[0])
	if err != nil || json.Unmarshal(data, &l) != nil || l.User == "" || l.Password == "" {
		return l, usageErr("the broker credentials file %s cannot be used", paths[0])
	}
	return l, nil
}

func (a *app) serve(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return a.serveUntil(ctx, args)
}

// serveUntil runs the service until ctx ends.
func (a *app) serveUntil(ctx context.Context, args []string) error {
	fs, c := newFlags("serve")
	if _, err := parse(fs, args, 0, 0); err != nil {
		return err
	}
	cfg, err := loadConfig(c.config)
	if err != nil {
		return err
	}
	sv := cfg.Serve
	for _, k := range sv.ReportKinds {
		if slices.Contains(sv.Kinds, k) {
			return usageErr("config: the kind %s is in both kinds and report_kinds", k)
		}
	}
	if cfg.Broker.URL == "" || sv.IssuerSeedFile == "" || sv.FolderPrefix == "" || len(sv.Kinds)+len(sv.ReportKinds) == 0 || sv.PodTag == "" || sv.ClientID == "" || sv.ClientSecret == "" {
		return usageErr("config: serve needs [broker] url and [serve] issuer_seed_file, folder_prefix, kinds, pod_tag, client_id and client_secret")
	}
	recordsDir, recordsFolder, err := a.recordsSettings()
	if err != nil {
		return err
	}
	seed, err := os.ReadFile(secretfile.Paths(sv.IssuerSeedFile, a.environ, a.home)[0])
	if err != nil {
		return usageErr("the issuer seed file cannot be read")
	}
	issuer, err := nkeys.FromSeed([]byte(strings.TrimSpace(string(seed))))
	if err != nil {
		return usageErr("the issuer seed file does not hold a seed")
	}
	creds, err := a.readLogin(cfg.Broker.ServeCredentials)
	if err != nil {
		return err
	}
	signing, err := a.signingKey(sv.TokenKeyFile)
	if err != nil {
		return err
	}
	bucket := func() (bucketAPI, error) { return a.openWith(c, cfg) }
	api := sv.TailscaleAPI
	if api == "" {
		api = defaultTailscaleAPI
	}
	keys := &tailscaleAPI{base: api, http: &http.Client{Timeout: 30 * time.Second}, creds: func() (string, string, error) {
		values, err := a.secrets(c)
		if err != nil {
			return "", "", err
		}
		v, err := secretValues(values, sv.ClientID, sv.ClientSecret)
		if err != nil {
			return "", "", err
		}
		return v[0], v[1], nil
	}}
	nc, err := nats.Connect(cfg.Broker.URL, nats.UserInfo(creds.User, creds.Password), nats.Name("cistore-serve"), nats.MaxReconnects(-1), nats.Timeout(10*time.Second))
	if err != nil {
		return fmt.Errorf("the broker refused the connection")
	}
	defer nc.Close()
	s := newJobServer(nc, issuer, sv.FolderPrefix, sv.Kinds, sv.ReportKinds, sv.PodTag, signing, bucket, keys)
	s.logf = func(format string, args ...any) { fmt.Fprintf(a.errs, "cistore serve: "+format+"\n", args...) }
	if a.now != nil {
		s.now = a.now
	}
	if err := s.start(); err != nil {
		return fmt.Errorf("serve: cannot subscribe")
	}
	if a.ready != nil {
		a.ready()
	}
	kept := make(chan struct{})
	if recordsDir != "" {
		keeper := &recordKeeper{dir: recordsDir, prefix: recordsFolder, bucket: bucket, report: s.reportOf, logf: s.logf, every: a.recordsEvery, logged: map[string]bool{}}
		if keeper.every <= 0 {
			keeper.every = recordsEvery
		}
		go func() { keeper.run(ctx); close(kept) }()
	} else {
		close(kept)
	}
	fmt.Fprintln(a.out, "cistore serve: running")
	<-ctx.Done()
	<-kept
	return nc.Drain()
}
