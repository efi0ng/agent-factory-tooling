// Package brokerconf writes the pool's nats-server config: accounts that see nothing of each other except the
// services CI exports by name, and a login each with its credentials.
//
//	CI            the pool service and the job service, each on its own login; the only account with JetStream. Each login
//	              reaches its own bucket and nothing of the other's
//	AGENT         calls pods.request, pods.renew, pods.mine and pods.release
//	MONITOR       calls pods.list and cistore.reports (serve's last report of each job) and nothing else
//	OWNER         the owner's computers (one shared login): send a computer's list of what waits on the owner, read the
//	              merged list, answer and collect answers, on the needs-you service's subjects and nothing else
//	JOBCALLER     calls jobs.start, jobs.get, jobs.list and jobs.stop and nothing else. The agents and the monitor get no
//	              jobs. subject: a job runs as ci, so only ci's own login starts one
//	CISTORE_JOBS  cistore's: its `serve` login, the drivers' login and, through the auth callout, one short-lived user
//	              per job token (see cmd/cistore). Every login above is an auth_user: it never goes through the callout.
//	              A job token's holder also reaches needsyou.pod.<its id>.* (its own list and answers), never the owner's
//	              subjects or another pod's.
//
// The CI account has three service logins, each reaching only its own bucket: pool, jobs and needsyou.
package brokerconf

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nats-io/nkeys"

	"github.com/efi0ng/agent-factory-tooling/internal/jobs"
	"github.com/efi0ng/agent-factory-tooling/internal/needsyou"
	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

// Files written into the output folder.
const (
	ConfigFile   = "nats-server.conf"
	PoolCred     = "pool.json"
	AgentCred    = "agent.json"
	MonitorCred  = "monitor.json"
	ServeCred    = "serve.json"
	DriverCred   = "driver.json"
	JobsCred     = "jobs.json"      // the job service's login
	CallerCred   = "jobcaller.json" // the login that starts, reads and stops jobs
	NeedsYouCred = "needsyou.json"  // the needs-you service's login
	OwnerCred    = "owner.json"     // the owner's computers' shared login
	// IssuerSeedFile holds the seed of the key that signs the auth callout's answers, for `cistore serve` only.
	IssuerSeedFile = "cistore-issuer.seed"
)

// JobsAccount is the account job users are put in by the callout.
const JobsAccount = "CISTORE_JOBS"

// JobCallerAccount is the account that calls the job service.
const JobCallerAccount = "JOBCALLER"

// OwnerAccount is the account of the owner's computers.
const OwnerAccount = "OWNER"

// Credentials is one login.
type Credentials struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

// LoadCredentials reads a credentials file.
func LoadCredentials(path string) (Credentials, error) {
	var c Credentials
	data, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil || c.User == "" || c.Password == "" {
		return c, fmt.Errorf("%s is not a credentials file", path)
	}
	return c, nil
}

// Logins are the static logins, with fresh passwords, and the seed of the callout's issuer key.
type Logins struct {
	Pool, Agent, Monitor, Serve, Driver, Jobs, Caller, NeedsYou, Owner Credentials
	IssuerSeed                                                         string
}

// NewLogins makes the logins and the issuer key; passwords and the key come from r (crypto/rand when nil).
func NewLogins(r io.Reader) (Logins, error) {
	if r == nil {
		r = rand.Reader
	}
	var l Logins
	for _, c := range []*Credentials{&l.Pool, &l.Agent, &l.Monitor, &l.Serve, &l.Driver, &l.Jobs, &l.Caller, &l.NeedsYou, &l.Owner} {
		raw := make([]byte, 24)
		if _, err := io.ReadFull(r, raw); err != nil {
			return l, err
		}
		c.Password = hex.EncodeToString(raw)
	}
	l.Pool.User, l.Agent.User, l.Monitor.User, l.Serve.User, l.Driver.User = "pool", "agent", "monitor", "serve", "driver"
	l.Jobs.User, l.Caller.User = "jobs", "jobcaller"
	l.NeedsYou.User, l.Owner.User = "needsyou", "owner"
	raw := make([]byte, 32)
	if _, err := io.ReadFull(r, raw); err != nil {
		return l, err
	}
	kp, err := nkeys.FromRawSeed(nkeys.PrefixByteAccount, raw)
	if err != nil {
		return l, err
	}
	seed, err := kp.Seed()
	if err != nil {
		return l, err
	}
	l.IssuerSeed = string(seed)
	return l, nil
}

// cistore's subjects. serve takes the token requests, each job's link and written subjects, and answers the callout;
// a driver asks for tokens, hears every written and asks for the last one of a key; a job's own user is granted by serve.
const (
	subjectCallout = "$SYS.REQ.USER.AUTH"
	subjectToken   = "cistore.token.request"
	subjectWritten = "cistore.written.>"
	subjectLookup  = "cistore.lookup"  // a driver asks serve for the last written event of a key
	subjectReports = "cistore.reports" // the monitor asks serve for the last report of each job
	subjectReport  = "cistore.job.*.report"
)

// agentServices and monitorServices are what CI exports to each account.
var (
	agentServices   = []string{pool.SubjectRequest, pool.SubjectRenew, pool.SubjectMine, pool.SubjectRelease}
	monitorServices = []string{pool.SubjectList}
)

// bucketPublish is all a service's login may publish: the writes to its bucket and the JetStream calls a key-value
// client makes on the bucket's own stream. Nothing that purges or deletes a stream, nothing of another bucket.
func bucketPublish(bucket string) []string {
	stream := "KV_" + bucket
	return []string{"$JS.API.INFO", "$KV." + bucket + ".>",
		"$JS.API.STREAM.CREATE." + stream, "$JS.API.STREAM.UPDATE." + stream, "$JS.API.STREAM.INFO." + stream,
		"$JS.API.STREAM.MSG.GET." + stream, "$JS.API.DIRECT.GET." + stream, "$JS.API.DIRECT.GET." + stream + ".>",
		"$JS.API.CONSUMER.CREATE." + stream, "$JS.API.CONSUMER.CREATE." + stream + ".>",
		"$JS.API.CONSUMER.DURABLE.CREATE." + stream + ".>", "$JS.API.CONSUMER.INFO." + stream + ".>",
		"$JS.API.CONSUMER.DELETE." + stream + ".>", "$JS.API.CONSUMER.MSG.NEXT." + stream + ".>", "$JS.ACK." + stream + ".>"}
}

func list(items []string) string {
	quoted := make([]string, len(items))
	for i, s := range items {
		quoted[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}

// Text is the nats-server config for the broker b and the logins l.
func Text(b pool.Broker, l Logins) (string, error) {
	host, port, err := net.SplitHostPort(b.Listen)
	if err != nil || host == "" {
		return "", fmt.Errorf("broker.listen %q is not host:port", b.Listen)
	}
	if n, err := strconv.Atoi(port); err != nil || n < -1 || n == 0 || n > 65535 {
		return "", fmt.Errorf("broker.listen %q has no usable port", b.Listen)
	}
	if b.StoreDir == "" {
		return "", fmt.Errorf("broker.store_dir is needed")
	}
	var out strings.Builder
	fmt.Fprintf(&out, "# generated by pod-pool broker-config; do not edit\nserver_name: \"pod-pool\"\nhost: %q\nport: %s\n", host, port)
	fmt.Fprintf(&out, "jetstream {\n  store_dir: %q\n  max_memory_store: 16MB\n  max_file_store: 256MB\n}\n", b.StoreDir)
	var exports, agentImports, monitorImports, callerImports, ownerImports, podImports []string
	for _, s := range agentServices {
		exports = append(exports, fmt.Sprintf("{service: %q, accounts: [\"AGENT\"]}", s))
		agentImports = append(agentImports, fmt.Sprintf("{service: {account: \"CI\", subject: %q}}", s))
	}
	for _, s := range monitorServices {
		exports = append(exports, fmt.Sprintf("{service: %q, accounts: [\"MONITOR\"]}", s))
		monitorImports = append(monitorImports, fmt.Sprintf("{service: {account: \"CI\", subject: %q}}", s))
	}
	for _, s := range jobs.Services {
		exports = append(exports, fmt.Sprintf("{service: %q, accounts: [%q]}", s, JobCallerAccount))
		callerImports = append(callerImports, fmt.Sprintf("{service: {account: \"CI\", subject: %q}}", s))
	}
	for _, s := range needsyou.OwnerServices {
		exports = append(exports, fmt.Sprintf("{service: %q, accounts: [%q]}", s, OwnerAccount))
		ownerImports = append(ownerImports, fmt.Sprintf("{service: {account: \"CI\", subject: %q}}", s))
	}
	for _, s := range needsyou.PodServices {
		exports = append(exports, fmt.Sprintf("{service: %q, accounts: [%q]}", s, JobsAccount))
		podImports = append(podImports, fmt.Sprintf("{service: {account: \"CI\", subject: %q}}", s))
	}
	ciUser := func(c Credentials, bucket string, services []string) string {
		return fmt.Sprintf("{user: %q, password: %q, permissions: {publish: {allow: %s}, subscribe: {allow: %s}, allow_responses: true}}",
			c.User, c.Password, list(bucketPublish(bucket)), list(append([]string{"_INBOX.>"}, services...)))
	}
	fmt.Fprintf(&out, "accounts {\n  CI {\n    jetstream: enabled\n    users = [%s, %s, %s]\n    exports = [%s]\n  }\n",
		ciUser(l.Pool, pool.Bucket, pool.Services), ciUser(l.Jobs, jobs.Bucket, jobs.Services),
		ciUser(l.NeedsYou, needsyou.Bucket, needsyou.Services), strings.Join(exports, ", "))
	fmt.Fprintf(&out, "  %s {\n    users = [{user: %q, password: %q}]\n    imports = [%s]\n  }\n", OwnerAccount, l.Owner.User, l.Owner.Password, strings.Join(ownerImports, ", "))
	fmt.Fprintf(&out, "  AGENT {\n    users = [{user: %q, password: %q}]\n    imports = [%s]\n  }\n", l.Agent.User, l.Agent.Password, strings.Join(agentImports, ", "))
	monitorImports = append(monitorImports, fmt.Sprintf("{service: {account: %q, subject: %q}}", JobsAccount, subjectReports))
	fmt.Fprintf(&out, "  MONITOR {\n    users = [{user: %q, password: %q}]\n    imports = [%s]\n  }\n", l.Monitor.User, l.Monitor.Password, strings.Join(monitorImports, ", "))
	fmt.Fprintf(&out, "  %s {\n    users = [{user: %q, password: %q}]\n    imports = [%s]\n  }\n", JobCallerAccount, l.Caller.User, l.Caller.Password, strings.Join(callerImports, ", "))
	serve := fmt.Sprintf("{user: %q, password: %q, permissions: {publish: {allow: %s}, subscribe: {allow: %s}, allow_responses: true}}",
		l.Serve.User, l.Serve.Password, list([]string{subjectWritten}),
		list([]string{subjectCallout, subjectToken, subjectLookup, subjectReports, subjectReport, "cistore.job.*.link", "cistore.job.*.written"}))
	driver := fmt.Sprintf("{user: %q, password: %q, permissions: {publish: {allow: %s}, subscribe: {allow: %s}}}",
		l.Driver.User, l.Driver.Password, list([]string{subjectToken, subjectLookup}), list([]string{subjectWritten, "_INBOX.>"}))
	fmt.Fprintf(&out, "  %s {\n    users = [%s, %s]\n    exports = [{service: %q, accounts: [\"MONITOR\"]}]\n    imports = [%s]\n  }\n}\n", JobsAccount, serve, driver, subjectReports, strings.Join(podImports, ", "))
	issuer, err := nkeys.FromSeed([]byte(l.IssuerSeed))
	if err != nil {
		return "", fmt.Errorf("the issuer seed: %w", err)
	}
	public, _ := issuer.PublicKey()
	static := []string{l.Pool.User, l.Agent.User, l.Monitor.User, l.Serve.User, l.Driver.User, l.Jobs.User, l.Caller.User, l.NeedsYou.User, l.Owner.User}
	fmt.Fprintf(&out, "authorization {\n  auth_callout {\n    issuer: %q\n    account: %q\n    auth_users: %s\n  }\n}\n", public, JobsAccount, list(static))
	return out.String(), nil
}

// Write makes new logins and an issuer key and writes the config, each login's credentials file and the seed (readable by their owner only) into dir.
func Write(dir string, b pool.Broker, r io.Reader) error {
	logins, err := NewLogins(r)
	if err != nil {
		return err
	}
	text, err := Text(b, logins)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(text), 0o600); err != nil {
		return err
	}
	files := map[string][]byte{IssuerSeedFile: []byte(logins.IssuerSeed + "\n")}
	for file, c := range map[string]Credentials{PoolCred: logins.Pool, AgentCred: logins.Agent, MonitorCred: logins.Monitor,
		ServeCred: logins.Serve, DriverCred: logins.Driver, JobsCred: logins.Jobs, CallerCred: logins.Caller, NeedsYouCred: logins.NeedsYou, OwnerCred: logins.Owner} {
		files[file], _ = json.Marshal(c)
	}
	for file, data := range files {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}
