// Package sigv4 signs S3 requests with AWS Signature Version 4, using the standard library only.
package sigv4

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Creds is an access key pair.
type Creds struct{ KeyID, Secret string }

const (
	// UnsignedPayload is the payload hash of a presigned URL, whose body is not known when it is made.
	UnsignedPayload = "UNSIGNED-PAYLOAD"
	algorithm       = "AWS4-HMAC-SHA256"
	timeFormat      = "20060102T150405Z"
	dateFormat      = "20060102"
	service         = "s3"
)

// Sign adds X-Amz-Date, X-Amz-Content-Sha256 and Authorization to req. Every header on req at the call is signed, so
// set the others first. payloadHash is the hex sha256 of the body (UnsignedPayload to skip it).
func Sign(req *http.Request, payloadHash string, c Creds, region string, t time.Time) {
	t = t.UTC()
	req.Header.Set("X-Amz-Date", t.Format(timeFormat))
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	names, block := canonicalHeaders(req)
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{
		req.Method, canonicalURI(req.URL), canonicalQuery(req.URL.Query()), block, signed, payloadHash,
	}, "\n")
	scope := credentialScope(t, region)
	sig := signature(c, region, t, canonical)
	req.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		algorithm, c.KeyID, scope, signed, sig))
}

// Presign returns u as a URL that carries its own signature for method, valid for ttl from t. The host is signed, and
// each header in signed (lower-case name, value): whoever uses the URL must send exactly those headers.
func Presign(method string, u *url.URL, ttl time.Duration, c Creds, region string, t time.Time, signed map[string]string) string {
	t = t.UTC()
	q := u.Query()
	q.Set("X-Amz-Algorithm", algorithm)
	q.Set("X-Amz-Credential", c.KeyID+"/"+credentialScope(t, region))
	q.Set("X-Amz-Date", t.Format(timeFormat))
	q.Set("X-Amz-Expires", fmt.Sprint(int64(ttl.Seconds())))
	names := []string{"host"}
	values := map[string]string{"host": u.Host}
	for name, v := range signed {
		names = append(names, name)
		values[name] = strings.Join(strings.Fields(v), " ")
	}
	sort.Strings(names)
	var block strings.Builder
	for _, name := range names {
		block.WriteString(name + ":" + values[name] + "\n")
	}
	list := strings.Join(names, ";")
	q.Set("X-Amz-SignedHeaders", list)
	query := canonicalQuery(q)
	canonical := strings.Join([]string{
		method, canonicalURI(u), query, block.String(), list, UnsignedPayload,
	}, "\n")
	sig := signature(c, region, t, canonical)
	return u.Scheme + "://" + u.Host + canonicalURI(u) + "?" + query + "&X-Amz-Signature=" + sig
}

func credentialScope(t time.Time, region string) string {
	return t.Format(dateFormat) + "/" + region + "/" + service + "/aws4_request"
}

func signature(c Creds, region string, t time.Time, canonicalRequest string) string {
	sum := sha256.Sum256([]byte(canonicalRequest))
	toSign := strings.Join([]string{algorithm, t.Format(timeFormat), credentialScope(t, region), hex.EncodeToString(sum[:])}, "\n")
	key := mac([]byte("AWS4"+c.Secret), t.Format(dateFormat))
	key = mac(key, region)
	key = mac(key, service)
	key = mac(key, "aws4_request")
	return hex.EncodeToString(mac(key, toSign))
}

func mac(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func canonicalHeaders(req *http.Request) (names []string, block string) {
	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	values := map[string]string{"host": host}
	for name, vs := range req.Header {
		clean := make([]string, len(vs))
		for i, v := range vs {
			clean[i] = strings.Join(strings.Fields(v), " ")
		}
		values[strings.ToLower(name)] = strings.Join(clean, ",")
	}
	for name := range values {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		b.WriteString(name + ":" + values[name] + "\n")
	}
	return names, b.String()
}

// canonicalURI encodes the decoded path once, as S3 wants (no double encoding, "/" kept).
func canonicalURI(u *url.URL) string {
	if u.Path == "" {
		return "/"
	}
	return encode(u.Path, false)
}

func canonicalQuery(q url.Values) string {
	var pairs []string
	for k, vs := range q {
		for _, v := range vs {
			pairs = append(pairs, encode(k, true)+"="+encode(v, true))
		}
	}
	sort.Strings(pairs)
	return strings.Join(pairs, "&")
}

// Encode is RFC 3986 percent-encoding as SigV4 defines it: letters, digits and -_.~ stay, every other byte is %XX.
func encode(s string, slash bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			b.WriteByte(c)
		case c == '/' && !slash:
			b.WriteByte(c)
		default:
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

// EncodePath is the form of an object path the canonical request and the request line both use.
func EncodePath(p string) string { return encode(p, false) }
