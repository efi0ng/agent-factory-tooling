// Package s3 is the few S3 calls cistore needs (HEAD, PUT, GET, list, presign), path-style, signed with SigV4.
//
// An error names the operation, the key and the HTTP status and S3 error code. It never carries a request URL (which
// can hold a query string), a response body or a credential.
package s3

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/sigv4"
)

// MetaSHA256 is the user-metadata header that holds an object's hex sha256 (an S3 listing gives only an ETag).
const MetaSHA256 = "X-Amz-Meta-Sha256"

// ErrNotFound is what an operation on a missing key wraps.
var ErrNotFound = errors.New("not found")

// Object is what a HEAD or a listing says about a key. SHA256 is empty when the object has no stored hash.
type Object struct {
	Key    string
	Size   int64
	SHA256 string
}

// Client talks to one bucket. Now is a seam for tests.
type Client struct {
	endpoint *url.URL
	bucket   string
	creds    sigv4.Creds
	region   string
	HTTP     *http.Client
	Now      func() time.Time
}

// New makes a client. An endpoint without a scheme is https. The region is the one in an endpoint host of the form
// s3.<region>.<domain>, else us-east-1.
func New(endpoint, bucket string, creds sigv4.Creds) (*Client, error) {
	if !strings.Contains(endpoint, "://") {
		endpoint = "https://" + endpoint
	}
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" {
		return nil, errors.New("the endpoint is not a host name or a URL")
	}
	region := "us-east-1"
	if parts := strings.Split(u.Hostname(), "."); len(parts) > 2 && parts[0] == "s3" {
		region = parts[1]
	}
	return &Client{endpoint: u, bucket: bucket, creds: creds, region: region, HTTP: &http.Client{}, Now: time.Now}, nil
}

// Error is a refused or failed operation.
type Error struct {
	Op, Key string
	Status  int    // 0 when no response came
	Code    string // the S3 error code, else the transport's reason
}

func (e *Error) Error() string {
	what := e.Op
	if e.Key != "" {
		what += " " + e.Key
	}
	if e.Status != 0 {
		return fmt.Sprintf("%s: HTTP %d %s", what, e.Status, e.Code)
	}
	return what + ": " + e.Code
}

// Is makes a 404 match ErrNotFound.
func (e *Error) Is(target error) bool {
	return target == ErrNotFound && e.Status == http.StatusNotFound
}

func (c *Client) target(key string, query url.Values) *url.URL {
	p := "/" + c.bucket
	if key != "" {
		p += "/" + key
	}
	u := &url.URL{Scheme: c.endpoint.Scheme, Host: c.endpoint.Host, Path: p, RawPath: sigv4.EncodePath(p)}
	if query != nil {
		u.RawQuery = strings.ReplaceAll(query.Encode(), "+", "%20")
	}
	return u
}

func (c *Client) do(ctx context.Context, op, key, method string, query url.Values, body io.Reader, size int64,
	payloadHash string, meta map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.target(key, query).String(), body)
	if err != nil {
		return nil, &Error{Op: op, Key: key, Code: "bad request"}
	}
	if body != nil {
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
	}
	for k, v := range meta {
		req.Header.Set(k, v)
	}
	sigv4.Sign(req, payloadHash, c.creds, c.region, c.Now())
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, &Error{Op: op, Key: key, Code: transportReason(ctx, err)}
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, &Error{Op: op, Key: key, Status: resp.StatusCode, Code: errorCode(resp)}
	}
	return resp, nil
}

// transportReason is why a request failed without the URL net/http puts in its error.
func transportReason(ctx context.Context, err error) string {
	if ctx.Err() != nil {
		return ctx.Err().Error()
	}
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return err.Error()
}

func errorCode(resp *http.Response) string {
	var body struct {
		Code string `xml:"Code"`
	}
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if xml.Unmarshal(data, &body) == nil && body.Code != "" && len(body.Code) < 64 {
		return body.Code
	}
	return http.StatusText(resp.StatusCode)
}

func objectOf(key string, h http.Header, size int64) Object {
	return Object{Key: key, Size: size, SHA256: strings.ToLower(h.Get(MetaSHA256))}
}

// Head returns what is stored under key; the error matches ErrNotFound when there is none.
func (c *Client) Head(ctx context.Context, key string) (Object, error) {
	resp, err := c.do(ctx, "head", key, http.MethodHead, nil, nil, 0, emptyHash, nil)
	if err != nil {
		return Object{}, err
	}
	resp.Body.Close()
	return objectOf(key, resp.Header, resp.ContentLength), nil
}

// Put stores size bytes of body under key with sha256 (hex, of those bytes) as its stored hash. md5 is the base64 MD5
// of the bytes: it is signed in as Content-MD5, which a bucket with Object Lock requires on every PUT.
func (c *Client) Put(ctx context.Context, key string, body io.Reader, size int64, sha, md5 string) error {
	resp, err := c.do(ctx, "put", key, http.MethodPut, nil, body, size, sha, map[string]string{MetaSHA256: sha, "Content-MD5": md5})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// Download is what Get found: the hash of the bytes written and the hash the object stores (empty if none).
type Download struct {
	SHA256, Stored string
	Size           int64
}

// Get copies the object to w.
func (c *Client) Get(ctx context.Context, key string, w io.Writer) (Download, error) {
	resp, err := c.do(ctx, "get", key, http.MethodGet, nil, nil, 0, emptyHash, nil)
	if err != nil {
		return Download{}, err
	}
	defer resp.Body.Close()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(w, h), resp.Body)
	if err != nil {
		return Download{}, &Error{Op: "get", Key: key, Code: transportReason(ctx, err)}
	}
	return Download{SHA256: hex.EncodeToString(h.Sum(nil)), Stored: objectOf(key, resp.Header, n).SHA256, Size: n}, nil
}

// List returns every object under prefix, following every page. Hashes are not in a listing: use Head.
func (c *Client) List(ctx context.Context, prefix string) ([]Object, error) {
	var out []Object
	token := ""
	for {
		q := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		// The prefix belongs in the query only: in the path S3 reads the request as a GET of an object.
		resp, err := c.do(ctx, "list", "", http.MethodGet, q, nil, 0, emptyHash, nil)
		if err != nil {
			var oerr *Error
			if errors.As(err, &oerr) {
				oerr.Key = prefix
			}
			return nil, err
		}
		var page struct {
			Truncated bool   `xml:"IsTruncated"`
			Next      string `xml:"NextContinuationToken"`
			Contents  []struct {
				Key  string `xml:"Key"`
				Size string `xml:"Size"`
			} `xml:"Contents"`
		}
		err = xml.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, &Error{Op: "list", Key: prefix, Code: "unreadable listing"}
		}
		for _, o := range page.Contents {
			size, _ := strconv.ParseInt(o.Size, 10, 64)
			out = append(out, Object{Key: o.Key, Size: size})
		}
		if !page.Truncated || page.Next == "" {
			return out, nil
		}
		token = page.Next
	}
}

// Presign is a URL that lets its holder do method (GET or PUT) on key for ttl, sending exactly the headers in signed.
func (c *Client) Presign(method, key string, ttl time.Duration, signed map[string]string) string {
	return sigv4.Presign(method, c.target(key, nil), ttl, c.creds, c.region, c.Now(), signed)
}

// The sha256 of no bytes: the payload hash of a request without a body.
const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
