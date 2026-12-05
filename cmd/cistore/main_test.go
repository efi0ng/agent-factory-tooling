package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/sigv4"
)

const (
	testKeyID  = "AKIATESTKEYID0000000"
	testSecret = "test-secret-value-never-printed"
)

// fakeS3 is an in-memory bucket on 127.0.0.1 (a server on all interfaces makes Windows Firewall ask).
type fakeS3 struct {
	*httptest.Server
	mu       sync.Mutex
	objects  map[string]fakeObject
	writes   int // PUTs accepted
	pageSize int
	onHead   func() // called, under the lock, before each HEAD is answered
	deny     bool   // answer every request 403 with a body that repeats the credentials
}

type fakeObject struct {
	data []byte
	meta string
}

func newFakeS3(t *testing.T) *fakeS3 {
	f := &fakeS3{objects: map[string]fakeObject{}, pageSize: 1000}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeS3) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deny {
		w.WriteHeader(403)
		fmt.Fprintf(w, "<Error><Code>AccessDenied</Code><Message>key %s secret %s url %s</Message></Error>", testKeyID, testSecret, r.URL.String())
		return
	}
	presigned := f.presignedOK(r)
	if !presigned && !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential="+testKeyID+"/") {
		w.WriteHeader(403)
		return
	}
	key := strings.TrimPrefix(r.URL.Path, "/bkt/")
	if r.Method == http.MethodHead && f.onHead != nil {
		f.onHead()
	}
	switch {
	case r.Method == http.MethodPut:
		data, _ := io.ReadAll(r.Body)
		// An Object Lock bucket (B2) wants the content's MD5 on every PUT, and checks it.
		sumMD5 := md5.Sum(data)
		if got := r.Header.Get("Content-MD5"); got == "" {
			w.WriteHeader(400)
			fmt.Fprint(w, "<Error><Code>InvalidRequest</Code><Message>Content-MD5 OR x-amz-checksum- HTTP header is required for Put Object requests with Object Lock parameters</Message></Error>")
			return
		} else if got != base64.StdEncoding.EncodeToString(sumMD5[:]) {
			w.WriteHeader(400)
			fmt.Fprint(w, "<Error><Code>BadDigest</Code></Error>")
			return
		}
		if sum := sha256.Sum256(data); !presigned && hex.EncodeToString(sum[:]) != r.Header.Get("X-Amz-Content-Sha256") {
			w.WriteHeader(400)
			return
		}
		f.objects[key] = fakeObject{data, r.Header.Get("X-Amz-Meta-Sha256")}
		f.writes++
	case r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2":
		if r.URL.Path != "/bkt" && r.URL.Path != "/bkt/" { // S3 reads any other path as an object GET
			w.WriteHeader(404)
			fmt.Fprint(w, "<Error><Code>NoSuchKey</Code></Error>")
			return
		}
		f.list(w, r)
	case r.Method == http.MethodGet || r.Method == http.MethodHead:
		obj, ok := f.objects[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		if obj.meta != "" {
			w.Header().Set("X-Amz-Meta-Sha256", obj.meta)
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(obj.data)))
		if r.Method == http.MethodGet {
			w.Write(obj.data)
		}
	}
}

func (f *fakeS3) list(w http.ResponseWriter, r *http.Request) {
	prefix, token := r.URL.Query().Get("prefix"), r.URL.Query().Get("continuation-token")
	var keys []string
	for k := range f.objects {
		if strings.HasPrefix(k, prefix) && k > token {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	type content struct {
		Key  string
		Size int
	}
	page := struct {
		XMLName               xml.Name `xml:"ListBucketResult"`
		IsTruncated           bool
		NextContinuationToken string `xml:",omitempty"`
		Contents              []content
	}{}
	for i, k := range keys {
		if i == f.pageSize {
			page.IsTruncated, page.NextContinuationToken = true, keys[i-1]
			break
		}
		page.Contents = append(page.Contents, content{k, len(f.objects[k].data)})
	}
	xml.NewEncoder(w).Encode(page)
}

func (f *fakeS3) seed(key, text string) string {
	sum := sha256.Sum256([]byte(text))
	f.objects[key] = fakeObject{[]byte(text), hex.EncodeToString(sum[:])}
	return hex.EncodeToString(sum[:])
}

// project writes the config and one secrets file for the fake and returns the flags that select them.
func (f *fakeS3) project(t *testing.T) []string {
	dir := t.TempDir()
	config := filepath.Join(dir, "cistore.toml")
	secrets := filepath.Join(dir, "secrets.env")
	write(t, config, "[keys]\nendpoint = \"EP\"\nbucket = \"BK\"\nkey_id = \"KID\"\nsecret = \"SEC\"\n")
	write(t, secrets, fmt.Sprintf("EP=%s\nBK=bkt\nKID=%s\nSEC=%s\n", f.URL, testKeyID, testSecret))
	return []string{"--config", config, "--secrets-file", secrets}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

type fakeClock struct {
	now   time.Time
	polls []time.Time
}

func (c *fakeClock) Now() time.Time { return c.now }
func (c *fakeClock) Sleep(_ context.Context, d time.Duration) error {
	c.now = c.now.Add(d)
	return nil
}

func run(t *testing.T, w Waiter, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	a := &app{out: &out, errs: &errs, home: t.TempDir(), waiter: w}
	code = a.run(args)
	return code, out.String(), errs.String()
}

func TestPutIfAbsentWritesNothingWhenTheKeyExists(t *testing.T) {
	f := newFakeS3(t)
	f.seed("ci/marker", "first")
	file := filepath.Join(t.TempDir(), "m.txt")
	write(t, file, "second")
	flags := f.project(t)

	code, out, errs := run(t, nil, append([]string{"put", "ci/marker", file, "--if-absent"}, flags...)...)
	if code != 0 || !strings.HasPrefix(out, "exists ci/marker") || f.writes != 0 || string(f.objects["ci/marker"].data) != "first" {
		t.Fatalf("existing key: code %d out %q err %q writes %d data %q", code, out, errs, f.writes, f.objects["ci/marker"].data)
	}
	code, out, errs = run(t, nil, append([]string{"put", "ci/new", file, "--if-absent"}, flags...)...)
	if code != 0 || f.writes != 1 || string(f.objects["ci/new"].data) != "second" || f.objects["ci/new"].meta == "" {
		t.Fatalf("new key: code %d out %q err %q writes %d", code, out, errs, f.writes)
	}
}

func TestGetRefusesContentWithAnotherHash(t *testing.T) {
	f := newFakeS3(t)
	want := f.seed("ci/a", "right")
	dest := filepath.Join(t.TempDir(), "out.txt")
	flags := f.project(t)

	wrong := strings.Repeat("0", 64)
	code, _, errs := run(t, nil, append([]string{"get", "ci/a", dest, "--sha256", wrong}, flags...)...)
	if _, err := os.Stat(dest); code != 1 || err == nil || !strings.Contains(errs, "sha256") {
		t.Fatalf("mismatch: code %d err %q, out file exists=%v; want exit 1 and nothing written", code, errs, err == nil)
	}
	if code, _, errs = run(t, nil, append([]string{"get", "ci/a", dest, "--sha256", want}, flags...)...); code != 0 {
		t.Fatalf("matching hash refused: %q", errs)
	}
	if data, _ := os.ReadFile(dest); string(data) != "right" {
		t.Errorf("out = %q", data)
	}
}

func TestPutDirNeverFollowsALink(t *testing.T) {
	f := newFakeS3(t)
	dir := t.TempDir()
	secret := filepath.Join(t.TempDir(), "deploy-key")
	write(t, secret, "PRIVATE-KEY-MATERIAL")
	folder := filepath.Join(dir, "logs")
	os.MkdirAll(filepath.Join(folder, "sub"), 0o755)
	write(t, filepath.Join(folder, "a.log"), "a")
	write(t, filepath.Join(folder, "sub", "b.log"), "b")
	// Windows without the right to make symlinks can still make a junction, so a folder link is the floor.
	fileLink := makeLink(secret, filepath.Join(folder, "key-link"), false)
	dirLink := makeLink(filepath.Dir(secret), filepath.Join(folder, "dir-link"), true)
	if !fileLink && !dirLink {
		t.Skip("cannot make a link here")
	}
	t.Logf("file link made: %v, folder link made: %v", fileLink, dirLink)

	code, out, errs := run(t, nil, append([]string{"put-dir", "ci/run1", folder}, f.project(t)...)...)
	if code != 0 {
		t.Fatalf("code %d err %q", code, errs)
	}
	var keys []string
	for k, o := range f.objects {
		keys = append(keys, k)
		if strings.Contains(string(o.data), "PRIVATE") {
			t.Errorf("%s holds the linked file's content", k)
		}
	}
	sort.Strings(keys)
	if got := strings.Join(keys, ","); got != "ci/run1/a.log,ci/run1/sub/b.log" {
		t.Errorf("uploaded %s; want only the two regular files, named relative to the folder\n%s", got, out)
	}
	// A folder that is itself a link is refused.
	top := filepath.Join(dir, "top-link")
	if !makeLink(folder, top, true) {
		return
	}
	if code, _, _ = run(t, nil, append([]string{"put-dir", "ci/x", top}, f.project(t)...)...); code == 0 {
		t.Error("a link given as the folder was accepted")
	}
}

// makeLink makes a symlink, or for a folder on Windows a junction when symlinks are not allowed.
func makeLink(target, link string, isDir bool) bool {
	if os.Symlink(target, link) == nil {
		return true
	}
	return runtime.GOOS == "windows" && isDir && exec.Command("cmd", "/c", "mklink", "/J", link, target).Run() == nil
}

func TestWaitPollsAtMostOnceEveryTenSeconds(t *testing.T) {
	f := newFakeS3(t)
	clock := &fakeClock{now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
	// Count each HEAD with the fake clock's time; the key appears after 35 virtual seconds.
	var polls []time.Time
	f.mu.Lock()
	f.onHead = func() {
		polls = append(polls, clock.now)
		if clock.now.Sub(polls[0]) >= 35*time.Second {
			f.seed("ci/done", "x")
		}
	}
	f.mu.Unlock()
	flags := f.project(t)

	code, out, errs := run(t, newPollWaiter(clock), append([]string{"wait", "ci/done", "--timeout", "120"}, flags...)...)
	if want := sha256.Sum256([]byte("x")); code != 0 || out != "stored "+hex.EncodeToString(want[:])+"\n" {
		t.Fatalf("code %d out %q err %q", code, out, errs)
	}
	if len(polls) != 5 {
		t.Fatalf("polled %d times at %v; want 5 (0, 10, 20, 30, 40 s)", len(polls), polls)
	}
	for i := 1; i < len(polls); i++ {
		if gap := polls[i].Sub(polls[i-1]); gap < 10*time.Second {
			t.Errorf("polls %d and %d are %v apart", i-1, i, gap)
		}
	}
	// A key that never comes: the wait ends at its timeout, still never polling twice within 10 s.
	polls = nil
	code, _, errs = run(t, newPollWaiter(clock), append([]string{"wait", "ci/never", "--timeout", "25"}, flags...)...)
	if code != 1 || len(polls) != 3 || !strings.Contains(errs, "not there after 25 s") {
		t.Errorf("timeout: code %d, %d polls, err %q; want exit 1 after 3 polls", code, len(polls), errs)
	}
}

func TestNoErrorPrintsAValueOrAQueryString(t *testing.T) {
	f := newFakeS3(t)
	file := filepath.Join(t.TempDir(), "f.txt")
	write(t, file, "data")
	flags := f.project(t)
	f.deny = true
	dead := httptest.NewServer(nil)
	deadURL := dead.URL
	dead.Close() // a closed port: the transport's error would carry the URL

	secretsOnly := filepath.Join(t.TempDir(), "s.env")
	write(t, secretsOnly, fmt.Sprintf("EP=%s\nBK=bkt\nKID=%s\n", f.URL, testKeyID)) // no SEC
	badLine := filepath.Join(t.TempDir(), "bad.env")
	write(t, badLine, "EP=x\n"+testSecret+" is not a pair\n")
	deadFiles := filepath.Join(t.TempDir(), "dead.env")
	write(t, deadFiles, fmt.Sprintf("EP=%s\nBK=bkt\nKID=%s\nSEC=%s\n", deadURL, testKeyID, testSecret))
	config := flags[1]

	runs := map[string][]string{
		"denied put":    append([]string{"put", "ci/k", file}, flags...),
		"denied get":    append([]string{"get", "ci/k", filepath.Join(t.TempDir(), "o")}, flags...),
		"denied list":   append([]string{"list", "ci/"}, flags...),
		"denied sync":   append([]string{"sync", "ci/", t.TempDir()}, flags...),
		"missing key":   {"list", "ci/", "--config", config, "--secrets-file", secretsOnly},
		"bad line":      {"list", "ci/", "--config", config, "--secrets-file", badLine},
		"dead endpoint": {"list", "ci/", "--config", config, "--secrets-file", deadFiles},
	}
	for name, args := range runs {
		code, out, errs := run(t, nil, args...)
		all := out + errs
		if code == 0 {
			t.Errorf("%s: succeeded", name)
		}
		for _, bad := range []string{testSecret, testKeyID, "X-Amz", "list-type", "prefix=", "continuation-token"} {
			if strings.Contains(all, bad) {
				t.Errorf("%s: output contains %q: %s", name, bad, all)
			}
		}
		if strings.Count(strings.TrimSpace(errs), "\n") > 0 {
			t.Errorf("%s: error is not one line: %q", name, errs)
		}
	}
	_, _, errs := run(t, nil, runs["missing key"]...)
	if !strings.Contains(errs, "SEC is missing from the secrets files") {
		t.Errorf("missing key: %q", errs)
	}
}

// Claim: list and sync ask the bucket's own path (the prefix only in the query), as S3 needs.
func TestListAndSyncAskTheBucketPath(t *testing.T) {
	f := newFakeS3(t)
	f.seed("ci/run1/a.txt", "a")
	f.seed("ci/run1/sub/b.txt", "b")
	f.seed("ci/other/c.txt", "c")
	flags := f.project(t)
	code, out, errs := run(t, nil, append([]string{"list", "ci/run1/"}, flags...)...)
	if code != 0 || out != "ci/run1/a.txt\t1\nci/run1/sub/b.txt\t1\n" {
		t.Fatalf("list: %d %q %q", code, out, errs)
	}
	dest := t.TempDir()
	if code, _, errs = run(t, nil, append([]string{"sync", "ci/run1", dest}, flags...)...); code != 0 {
		t.Fatalf("sync: %d %q", code, errs)
	}
	if data, _ := os.ReadFile(filepath.Join(dest, "sub", "b.txt")); string(data) != "b" {
		t.Errorf("sync wrote %q", data)
	}
}

// presignedOK checks a presigned request the way S3 does: it recomputes the signature from the request's own method,
// path, query and the headers named in X-Amz-SignedHeaders (read from the request), so a link used with another
// header value, or without a signed header, is not accepted.
func (f *fakeS3) presignedOK(r *http.Request) bool {
	q := r.URL.Query()
	given := q.Get("X-Amz-Signature")
	if given == "" || !strings.HasPrefix(q.Get("X-Amz-Credential"), testKeyID+"/") {
		return false
	}
	signed := map[string]string{}
	for _, name := range strings.Split(q.Get("X-Amz-SignedHeaders"), ";") {
		if name != "host" {
			signed[name] = r.Header.Get(name)
		}
	}
	date, err := time.Parse("20060102T150405Z", q.Get("X-Amz-Date"))
	secs, err2 := strconv.Atoi(q.Get("X-Amz-Expires"))
	if err != nil || err2 != nil {
		return false
	}
	u := &url.URL{Scheme: "http", Host: r.Host, Path: r.URL.Path}
	want := sigv4.Presign(r.Method, u, time.Duration(secs)*time.Second, sigv4.Creds{KeyID: testKeyID, Secret: testSecret}, "us-east-1", date, signed)
	return strings.HasSuffix(want, "&X-Amz-Signature="+given)
}
