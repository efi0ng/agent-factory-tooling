package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/pool"
	"github.com/efi0ng/agent-factory-tooling/internal/s3"
)

const (
	recordsEvery = 10 * time.Second // how often the folder is looked at
	recordsLast  = 5 * time.Second  // what the pass at shutdown may take
)

// recordKeeper stores the pod records the pool leaves in a folder (`pod-pool serve` with POD_POOL_RECORDS), each once, in
// the bucket, with the last report serve holds for the pod. A file is deleted only after its object is stored, so a bucket
// that is down loses nothing; a record not yet stored when the box is destroyed is lost.
type recordKeeper struct {
	dir, prefix string
	bucket      func() (bucketAPI, error)
	report      func(pod string) json.RawMessage // the pod's last report, nil if serve holds none
	logf        func(format string, args ...any)
	every       time.Duration
	logged      map[string]bool // files already named as not records
	failure     string          // the last bucket failure logged, so an outage is one line
}

// run does a pass every `every` until ctx ends, then one last pass within recordsLast. Nothing here is on the path of a
// job's request: serve answers those from its own subscriptions.
func (k *recordKeeper) run(ctx context.Context) {
	tick := time.NewTicker(k.every)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			last, cancel := context.WithTimeout(context.Background(), recordsLast)
			k.pass(last)
			cancel()
			return
		case <-tick.C:
			k.pass(ctx)
		}
	}
}

// pass stores every record in the folder. It stops at the first bucket failure: the files stay for the next pass.
func (k *recordKeeper) pass(ctx context.Context) {
	entries, err := os.ReadDir(k.dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			k.logf("the records folder cannot be read: %v", err)
		}
		return
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".json") || ctx.Err() != nil {
			continue
		}
		path := filepath.Join(k.dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		r, ok := k.parse(name, data)
		if !ok {
			continue
		}
		if err := k.store(ctx, r); err != nil {
			if msg := err.Error(); msg != k.failure && ctx.Err() == nil {
				k.failure = msg
				k.logf("a pod's record is kept for the next try: %v", err)
			}
			return
		}
		k.failure = ""
		if err := os.Remove(path); err != nil {
			k.logf("record %s stored but its file cannot be removed: %v", name, err)
		}
	}
}

// parse is the record in data, or false after naming (once) why the file is not one.
func (k *recordKeeper) parse(name string, data []byte) (pool.Record, bool) {
	var r pool.Record
	why := ""
	switch err := json.Unmarshal(data, &r); {
	case err != nil:
		why = "it is not JSON of a record"
	case r.V != pool.RecordVersion || r.Pod == "" || r.Ended.IsZero() || r.FileName() != name:
		why = "it is not a version 1 record named for its end and pod"
	default:
		return r, true
	}
	if !k.logged[name] {
		k.logged[name] = true
		k.logf("%s is left where it is: %s", name, why)
	}
	return r, false
}

// removing is whether a pod's report says it was removing itself.
func removing(report json.RawMessage) bool {
	var r struct {
		Body struct {
			Removing bool `json:"removing"`
		} `json:"body"`
	}
	return json.Unmarshal(report, &r) == nil && r.Body.Removing
}

// store puts the record, with its report, under its key unless the key holds an object already: an overwrite would add a
// version to a locked bucket, so a key is written once.
func (k *recordKeeper) store(ctx context.Context, r pool.Record) error {
	if rep := k.report(r.Pod); len(rep) > 0 {
		r.Report = rep
		// A pod that was removing itself when the pool lost it went by its own idle watchdog.
		if r.Why == pool.WhyGone && removing(rep) {
			r.Why = pool.WhyIdle
		}
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	name := r.FileName()
	key := k.prefix + "/" + name[:4] + "-" + name[4:6] + "/" + name
	b, err := k.bucket()
	if err != nil {
		return err
	}
	if _, err := b.Head(ctx, key); err == nil {
		return nil
	} else if !errors.Is(err, s3.ErrNotFound) {
		return err
	}
	sha, sum := sha256.Sum256(data), md5.Sum(data)
	return b.Put(ctx, key, bytes.NewReader(data), int64(len(data)), hex.EncodeToString(sha[:]), base64.StdEncoding.EncodeToString(sum[:]))
}

// reportOf is the last report serve holds for the job of that name.
func (s *jobServer) reportOf(job string) json.RawMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneReports()
	return s.reports[job].raw
}

// recordsSettings is the folder serve takes pod records from and the bucket folder it stores them in, from the
// environment: CISTORE_POD_RECORDS and CISTORE_POD_RECORDS_FOLDER, both or neither.
func (a *app) recordsSettings() (dir, folder string, err error) {
	for _, kv := range a.environ {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "CISTORE_POD_RECORDS":
			dir = v
		case "CISTORE_POD_RECORDS_FOLDER":
			folder = strings.Trim(v, "/")
		}
	}
	if (dir == "") != (folder == "") {
		return "", "", usageErr("CISTORE_POD_RECORDS and CISTORE_POD_RECORDS_FOLDER are set together or not at all")
	}
	return dir, folder, nil
}
