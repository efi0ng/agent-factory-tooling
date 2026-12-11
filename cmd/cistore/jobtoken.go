package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/jobtoken"
)

// maxTokenLife is the longest a job token lives: the job's own limit.
const maxTokenLife = 12 * time.Hour

// The subjects. A job user may publish cistore.job.<id>.> and subscribe _INBOX_<id>.> and nothing else.
const (
	subjectTokenRequest = jobtoken.Subject
	subjectJobLink      = "cistore.job.*.link"
	subjectJobWritten   = "cistore.job.*.written"
	subjectLookup       = "cistore.lookup"
	subjectCallout      = "$SYS.REQ.USER.AUTH"
	writtenPrefix       = "cistore.written."
)

var idPattern = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// validID is the only form of job id: it ends up in subjects and in a folder name, so no `.`, `*`, `>` or `/`.
func validID(id string) bool { return idPattern.MatchString(id) }

// claims are what a job token says. Folder is ends in "/".
type claims struct {
	Job    string `json:"job"`
	Kind   string `json:"kind"`
	Folder string `json:"folder"`
	Exp    int64  `json:"exp"` // unix seconds
}

var b64 = base64.RawURLEncoding

// signToken is base64url(claims JSON) "." base64url(Ed25519 signature of the first part).
func signToken(key ed25519.PrivateKey, c claims) string {
	payload, _ := json.Marshal(c)
	head := b64.EncodeToString(payload)
	return head + "." + b64.EncodeToString(ed25519.Sign(key, []byte(head)))
}

var errToken = errors.New("token refused")

// verifyToken checks the signature and the expiry, and that the folder is the one the job and kind imply.
func verifyToken(pub ed25519.PublicKey, token string, now time.Time, folderOf func(kind, id string) (string, bool)) (claims, error) {
	var c claims
	head, sig, ok := strings.Cut(token, ".")
	if !ok {
		return c, errToken
	}
	raw, err := b64.DecodeString(sig)
	if err != nil || !ed25519.Verify(pub, []byte(head), raw) {
		return c, errToken
	}
	payload, err := b64.DecodeString(head)
	if err != nil || json.Unmarshal(payload, &c) != nil {
		return c, errToken
	}
	folder, known := folderOf(c.Kind, c.Job)
	if !known || !validID(c.Job) || c.Folder != folder || !now.Before(time.Unix(c.Exp, 0)) {
		return c, errToken
	}
	return c, nil
}

// validKey says why key is not one object inside folder, or "". The allowed characters leave out `%` and `\` so a
// percent-encoded or Windows-style `..` is a refused character, not something a later layer might decode.
func validKey(folder, key string) string {
	if !strings.HasPrefix(key, folder) || len(key) == len(folder) {
		return "the key is not inside the job's folder"
	}
	if len(key) > 512 {
		return "the key is too long"
	}
	for _, seg := range strings.Split(key[len(folder):], "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "the key has an empty, . or .. part"
		}
		for _, r := range seg {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-+=,@~ ", r)) {
				return "the key has a character that is not allowed"
			}
		}
	}
	return ""
}

// writtenSubject is the subject a written event is relayed on. Its tail is the key with `/` as the token
// separator and every byte other than A-Z a-z 0-9 _ - written as %XX, so a `.`, `*`, `>` or space in a name can
// never make an extra token or a wildcard; a subscriber matches a folder with `cistore.written.<folder with / as .>.>`
// and decodes a token back with url.PathUnescape.
func writtenSubject(key string) string {
	segs := strings.Split(key, "/")
	for i, s := range segs {
		var b strings.Builder
		for j := 0; j < len(s); j++ {
			c := s[j]
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' {
				b.WriteByte(c)
			} else {
				fmt.Fprintf(&b, "%%%02X", c)
			}
		}
		segs[i] = b.String()
	}
	return writtenPrefix + strings.Join(segs, ".")
}

// keyOfSubject is the inverse of writtenSubject.
func keyOfSubject(subject string) (string, error) {
	tail, ok := strings.CutPrefix(subject, writtenPrefix)
	if !ok {
		return "", errors.New("not a written subject")
	}
	segs := strings.Split(tail, ".")
	for i, s := range segs {
		d, err := url.PathUnescape(s)
		if err != nil {
			return "", err
		}
		segs[i] = d
	}
	return strings.Join(segs, "/"), nil
}
