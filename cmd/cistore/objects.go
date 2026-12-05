package main

import (
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/s3"
)

// regularFile is an open regular file, the one the path named when it was checked: a link, a folder or anything
// else is refused, and so is a path swapped for another between the check and the open.
type regularFile struct {
	*os.File
	size int64
	md5  string // base64 of the content's MD5, set by sha256(): B2 wants it on every PUT under Object Lock
}

func openRegular(p string) (*regularFile, error) {
	before, err := os.Lstat(p)
	if err != nil {
		return nil, errors.New("cannot read " + p + ": " + reason(err))
	}
	if !before.Mode().IsRegular() {
		return nil, errors.New(p + " is not a regular file (links and folders are refused)")
	}
	f, err := os.Open(p)
	if err != nil {
		return nil, errors.New("cannot read " + p + ": " + reason(err))
	}
	after, err := f.Stat()
	if err != nil || !os.SameFile(before, after) {
		f.Close()
		return nil, errors.New(p + " changed while it was opened")
	}
	return &regularFile{File: f, size: after.Size()}, nil
}

func reason(err error) string {
	var perr *os.PathError
	if errors.As(err, &perr) {
		return perr.Err.Error()
	}
	return err.Error()
}

func (f *regularFile) sha256() (string, error) {
	h, m := sha256.New(), md5.New()
	if _, err := io.Copy(io.MultiWriter(h, m), f); err != nil {
		return "", errors.New("cannot read " + f.Name() + ": " + reason(err))
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", errors.New("cannot read " + f.Name() + ": " + reason(err))
	}
	f.md5 = base64.StdEncoding.EncodeToString(m.Sum(nil))
	return hex.EncodeToString(h.Sum(nil)), nil
}

// upload stores the file under key with its hash, within the upload limit. sha is the file's hash if known.
func upload(cl *s3.Client, key string, f *regularFile, sha string) error {
	if sha == "" || f.md5 == "" {
		var err error
		if sha, err = f.sha256(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	return cl.Put(ctx, key, f, f.size, sha, f.md5)
}

func head(cl *s3.Client, key string) (s3.Object, bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	obj, err := cl.Head(ctx, key)
	if errors.Is(err, s3.ErrNotFound) {
		return obj, false, nil
	}
	return obj, err == nil, err
}

func (a *app) put(args []string) error {
	fs, c := newFlags("put")
	ifAbsent := fs.Bool("if-absent", false, "")
	pos, err := parse(fs, args, 2, 0)
	if err != nil {
		return err
	}
	key, file := pos[0], pos[1]
	if job := a.jobFileOf(); job != "" {
		if *ifAbsent {
			return usageErr("put: --if-absent needs the bucket key, which a job's session does not hold")
		}
		if err := a.putViaSession(job, key, file); err != nil {
			return fmt.Errorf("put %s: %w", key, err)
		}
		fmt.Fprintln(a.out, "put "+key)
		return nil
	}
	cl, err := a.open(c)
	if err != nil {
		return err
	}
	if *ifAbsent {
		// B2 documents no conditional create, so HEAD first; this is safe with one writer.
		if _, found, err := head(cl, key); err != nil || found {
			if err == nil {
				fmt.Fprintln(a.out, "exists "+key)
			}
			return err
		}
	}
	f, err := openRegular(file)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := upload(cl, key, f, ""); err != nil {
		return err
	}
	fmt.Fprintln(a.out, "put "+key)
	return nil
}

func joinKey(prefix, rel string) string {
	prefix = strings.TrimRight(prefix, "/")
	if prefix == "" {
		return rel
	}
	return prefix + "/" + rel
}

// eachFile calls fn for each regular file under folder (rel is its slash name under folder); anything else is skipped
// and said so.
func (a *app) eachFile(folder string, fn func(rel, path string) error) (skipped int, err error) {
	err = filepath.WalkDir(folder, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return errors.New("cannot read " + p + ": " + reason(err))
		}
		if d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(folder, p)
		rel = filepath.ToSlash(rel)
		if !d.Type().IsRegular() {
			fmt.Fprintln(a.out, "skip "+rel+" (not a regular file)")
			skipped++
			return nil
		}
		return fn(rel, p)
	})
	return skipped, err
}

func (a *app) putDir(args []string) error {
	fs, c := newFlags("put-dir")
	noOverwrite := fs.Bool("no-overwrite", false, "")
	pos, err := parse(fs, args, 2, 0)
	if err != nil {
		return err
	}
	prefix, folder := pos[0], pos[1]
	if info, err := os.Lstat(folder); err != nil || !info.IsDir() {
		return errors.New(folder + " is not a folder (a link to one is refused)")
	}
	if job := a.jobFileOf(); job != "" {
		return a.putDirViaSession(job, prefix, folder, *noOverwrite)
	}
	cl, err := a.open(c)
	if err != nil {
		return err
	}
	var put, same int
	others, err := a.eachFile(folder, func(rel, p string) error {
		key := joinKey(prefix, rel)
		var sha string
		if *noOverwrite {
			if _, found, err := head(cl, key); err != nil {
				return err
			} else if found {
				fmt.Fprintln(a.out, "skip "+key+" (exists)")
				same++
				return nil
			}
		}
		f, err := openRegular(p)
		if err != nil {
			return err
		}
		defer f.Close()
		if !*noOverwrite {
			if sha, err = f.sha256(); err != nil {
				return err
			}
			if obj, found, err := head(cl, key); err != nil {
				return err
			} else if found && obj.SHA256 == sha {
				fmt.Fprintln(a.out, "skip "+key+" (same)")
				same++
				return nil
			}
		}
		if err := upload(cl, key, f, sha); err != nil {
			return err
		}
		fmt.Fprintln(a.out, "put "+key)
		put++
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "put-dir: %d put, %d skipped\n", put, same+others)
	return nil
}

var hexHash = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)

// fetch downloads key to a temporary file beside dest (or the system's), checks it against want (else the hash the
// object stores, if any) and only then moves it to dest. A mismatch leaves dest untouched. An empty dest is stdout.
func (a *app) fetch(cl *s3.Client, key, dest, want string) error {
	dir := os.TempDir()
	if dest != "" {
		dir = filepath.Dir(dest)
	}
	tmp, err := os.CreateTemp(dir, ".cistore-*")
	if err != nil {
		return errors.New("cannot write in " + dir + ": " + reason(err))
	}
	defer os.Remove(tmp.Name())
	ctx, cancel := context.WithTimeout(context.Background(), downloadLimit)
	defer cancel()
	got, err := cl.Get(ctx, key, tmp)
	if cerr := tmp.Close(); err == nil && cerr != nil {
		err = errors.New("cannot write " + dir + ": " + reason(cerr))
	}
	if err != nil {
		return err
	}
	if want == "" {
		want = got.Stored
	}
	if want != "" && !strings.EqualFold(want, got.SHA256) {
		return fmt.Errorf("get %s: sha256 is %s, not the expected %s; nothing written", key, got.SHA256, strings.ToLower(want))
	}
	if dest == "" {
		in, err := os.Open(tmp.Name())
		if err != nil {
			return errors.New("cannot read " + tmp.Name() + ": " + reason(err))
		}
		defer in.Close()
		_, err = io.Copy(a.out, in)
		return err
	}
	if err := os.Rename(tmp.Name(), dest); err != nil {
		return errors.New("cannot write " + dest + ": " + reason(err))
	}
	return nil
}

func (a *app) get(args []string) error {
	fs, c := newFlags("get")
	sha := fs.String("sha256", "", "")
	pos, err := parse(fs, args, 1, 1)
	if err != nil {
		return err
	}
	if *sha != "" && !hexHash.MatchString(*sha) {
		return usageErr("get: --sha256 is 64 hex digits")
	}
	cl, err := a.open(c)
	if err != nil {
		return err
	}
	dest := ""
	if len(pos) == 2 {
		dest = pos[1]
	}
	return a.fetch(cl, pos[0], dest, *sha)
}

func (a *app) list(args []string) error {
	fs, c := newFlags("list")
	pos, err := parse(fs, args, 1, 0)
	if err != nil {
		return err
	}
	cl, err := a.open(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	defer cancel()
	objects, err := cl.List(ctx, pos[0])
	if err != nil {
		return err
	}
	for _, o := range objects {
		fmt.Fprintf(a.out, "%s\t%d\n", o.Key, o.Size)
	}
	return nil
}

// wanted reports whether rel passes the comma separated globs (all pass when there are none); a glob is matched
// against the whole name and against its last element.
func wanted(globs []string, rel string) bool {
	if len(globs) == 0 {
		return true
	}
	for _, g := range globs {
		if ok, _ := path.Match(g, rel); ok {
			return true
		}
		if ok, _ := path.Match(g, path.Base(rel)); ok {
			return true
		}
	}
	return false
}

// current reports whether the file at dest already holds the object: same stored hash, or with no stored hash the
// same size.
func current(cl *s3.Client, o s3.Object, dest string) (bool, error) {
	info, err := os.Lstat(dest)
	if err != nil || !info.Mode().IsRegular() {
		return false, nil
	}
	remote, _, err := head(cl, o.Key)
	if err != nil {
		return false, err
	}
	if remote.SHA256 == "" {
		return info.Size() == o.Size, nil
	}
	f, err := openRegular(dest)
	if err != nil {
		return false, err
	}
	defer f.Close()
	sha, err := f.sha256()
	return sha == remote.SHA256, err
}

func (a *app) sync(args []string) error {
	fs, c := newFlags("sync")
	only := fs.String("only", "", "")
	pos, err := parse(fs, args, 2, 0)
	if err != nil {
		return err
	}
	prefix, folder := pos[0], pos[1]
	var globs []string
	for _, g := range strings.Split(*only, ",") {
		if g = strings.TrimSpace(g); g != "" {
			globs = append(globs, g)
		}
	}
	cl, err := a.open(c)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), callLimit)
	objects, err := cl.List(ctx, prefix)
	cancel()
	if err != nil {
		return err
	}
	under := prefix
	if under != "" && !strings.HasSuffix(under, "/") {
		under += "/"
	}
	var got, same int
	for _, o := range objects {
		rel := strings.TrimPrefix(o.Key, under)
		if rel == "" || strings.HasSuffix(rel, "/") || !wanted(globs, rel) {
			continue
		}
		if !filepath.IsLocal(filepath.FromSlash(rel)) {
			return errors.New("sync " + o.Key + ": the name would leave the folder")
		}
		dest := filepath.Join(folder, filepath.FromSlash(rel))
		if ok, err := current(cl, o, dest); err != nil {
			return err
		} else if ok {
			fmt.Fprintln(a.out, "skip "+o.Key+" (same)")
			same++
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return errors.New("cannot create " + filepath.Dir(dest) + ": " + reason(err))
		}
		if err := a.fetch(cl, o.Key, dest, ""); err != nil {
			return err
		}
		fmt.Fprintln(a.out, "get "+o.Key)
		got++
	}
	fmt.Fprintf(a.out, "sync: %d downloaded, %d unchanged\n", got, same)
	return nil
}

func (a *app) presign(args []string) error {
	fs, c := newFlags("presign")
	ttl := fs.Duration("ttl", 0, "")
	sha := fs.String("sha256", "", "")
	md5sum := fs.String("md5", "", "")
	pos, err := parse(fs, args, 2, 0)
	if err != nil {
		return err
	}
	method := map[string]string{"put": "PUT", "get": "GET"}[pos[0]]
	if method == "" {
		return usageErr("presign: the first argument is put or get")
	}
	if *ttl < time.Second || *ttl > 168*time.Hour {
		return usageErr("presign: --ttl is from 1s to 168h")
	}
	signed := map[string]string{}
	if *sha != "" {
		signed["x-amz-meta-sha256"] = *sha
	}
	if *md5sum != "" {
		signed["content-md5"] = *md5sum
	}
	cl, err := a.open(c)
	if err != nil {
		return err
	}
	fmt.Fprintln(a.out, cl.Presign(method, pos[1], *ttl, signed))
	return nil
}

// putDirViaSession is put-dir in client mode: every regular file goes through the session. There is no bucket key to
// ask what is stored, so nothing is skipped as unchanged and --no-overwrite is refused.
func (a *app) putDirViaSession(job, prefix, folder string, noOverwrite bool) error {
	if noOverwrite {
		return usageErr("put-dir: --no-overwrite needs the bucket key, which a job's session does not hold")
	}
	var put int
	others, err := a.eachFile(folder, func(rel, p string) error {
		key := joinKey(prefix, rel)
		if err := a.putViaSession(job, key, p); err != nil {
			return fmt.Errorf("put %s: %w", key, err)
		}
		fmt.Fprintln(a.out, "put "+key)
		put++
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(a.out, "put-dir: %d put, %d skipped\n", put, others)
	return nil
}
