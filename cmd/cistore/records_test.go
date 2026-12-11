package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
)

const recordsFolder = "ci-logs/pods"

// withRecords restarts serve with a folder for pod records and returns it.
func (e *env) withRecords() string {
	dir := filepath.Join(e.dir, "records")
	e.stop()
	e.environ = []string{"CISTORE_POD_RECORDS=" + dir, "CISTORE_POD_RECORDS_FOLDER=" + recordsFolder + "/"}
	e.startServe()
	return dir
}

// dropRecord leaves a record for pod in dir, as the pool does, and returns its file and its key.
func dropRecord(t *testing.T, dir, pod, why string) (file, key string) {
	t.Helper()
	r := pool.Record{V: pool.RecordVersion, Pod: pod, Kind: "session", Ended: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC), Why: why}
	data, _ := json.Marshal(r)
	os.MkdirAll(dir, 0o755)
	file = filepath.Join(dir, r.FileName())
	write(t, file, string(data))
	return file, recordsFolder + "/2030-01/" + r.FileName()
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func gone(path string) func() bool {
	return func() bool { _, err := os.Stat(path); return err != nil }
}

func (f *fakeS3) written() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.writes
}

// Claim: a record file reaches the bucket once, under its month, with the pod's last report, and a pod that was removing
// itself when the pool lost it reads "idle"; a key that holds an object is not written again; a file that is not a record
// is named once and left, and does not stop the others.
func TestRecordFileIsStoredOnceWithItsReport(t *testing.T) {
	e := newEnv(t)
	dir := e.withRecords()
	tok := e.token("dev", "pod-7", 0)
	conn, _, err := e.jobConn(tok.Token, "pod-7")
	if err != nil {
		t.Fatal(err)
	}
	removingReport := `{"v":1,"kind":"dev","every_s":60,"body":{"removing":true}}`
	report(t, conn, "pod-7", removingReport)
	os.MkdirAll(dir, 0o755)
	write(t, filepath.Join(dir, "notes.json"), "{not json")
	write(t, filepath.Join(dir, ".record-1.tmp"), "half")
	write(t, filepath.Join(dir, "20300101-000000-x.json"), `{"v":1,"pod":"other","ended":"2030-01-01T00:00:00Z"}`)
	seededFile, seededKey := dropRecord(t, dir, "pod-8", pool.WhyReleased)
	e.s3.mu.Lock()
	e.s3.seed(seededKey, "first")
	e.s3.mu.Unlock()
	file, key := dropRecord(t, dir, "pod-7", pool.WhyGone)
	waitUntil(t, "the records to be stored", func() bool { return gone(file)() && gone(seededFile)() })

	e.s3.mu.Lock()
	got := e.s3.objects[key].data
	seeded := string(e.s3.objects[seededKey].data)
	e.s3.mu.Unlock()
	var r pool.Record
	if err := json.Unmarshal(got, &r); err != nil || r.Pod != "pod-7" || r.Why != pool.WhyIdle || string(r.Report) != removingReport {
		t.Errorf("stored %s (%v)", got, err)
	}
	if seeded != "first" || e.s3.written() != 1 {
		t.Errorf("the key was written again: %q, %d writes", seeded, e.s3.written())
	}
	for _, left := range []string{"notes.json", ".record-1.tmp", "20300101-000000-x.json"} {
		if _, err := os.Stat(filepath.Join(dir, left)); err != nil {
			t.Errorf("%s was not left: %v", left, err)
		}
	}
	if n := strings.Count(e.errs.String(), "notes.json is left"); n != 1 {
		t.Errorf("notes.json named %d times:\n%s", n, e.errs.String())
	}
	if strings.Contains(e.errs.String(), ".record-1.tmp") {
		t.Errorf("a temp file was named:\n%s", e.errs.String())
	}
}

// Claim: while the bucket is down the file is kept and tried again; nothing is lost and nothing is written twice.
func TestRecordIsKeptWhileTheBucketIsDown(t *testing.T) {
	e := newEnv(t)
	dir := e.withRecords()
	e.s3.mu.Lock()
	e.s3.deny = true
	e.s3.mu.Unlock()
	file, key := dropRecord(t, dir, "pod-9", pool.WhyReleased)
	waitUntil(t, "the failure to be logged", func() bool { return strings.Contains(e.errs.String(), "kept for the next try") })
	if _, err := os.Stat(file); err != nil || e.s3.written() != 0 {
		t.Fatalf("file %v, writes %d", err, e.s3.written())
	}
	e.s3.mu.Lock()
	e.s3.deny = false
	e.s3.mu.Unlock()
	waitUntil(t, "the record to be stored", gone(file))
	e.s3.mu.Lock()
	_, there := e.s3.objects[key]
	e.s3.mu.Unlock()
	if !there || e.s3.written() != 1 {
		t.Errorf("stored %v, writes %d", there, e.s3.written())
	}
}

// Claim: with the bucket hanging, serve still answers a job's request, and a signal still ends it within seconds.
func TestServeAnswersAndEndsWhileTheBucketHangs(t *testing.T) {
	e := newEnv(t)
	dir := e.withRecords()
	release, entered := make(chan struct{}), make(chan struct{}, 1)
	t.Cleanup(func() { close(release) }) // runs before the fake bucket closes
	e.s3.onHead = func() {
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}
	dropRecord(t, dir, "pod-10", pool.WhyReleased)
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("the bucket was not asked")
	}
	if r := e.token("dev", "pod-11", 0); !r.OK {
		t.Fatalf("serve did not answer while the bucket hangs: %s", r.Error)
	}
	start := time.Now()
	e.stop()
	if took := time.Since(start); took > recordsLast+3*time.Second {
		t.Errorf("serve took %s to end", took)
	}
}
