package sigv4

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The examples are AWS's published ones ("Signature Calculations for the Authorization Header" and "Authenticating
// Requests: Using Query Parameters" in the S3 API reference); the expected values are copied from there.
var (
	awsCreds = Creds{KeyID: "AKIAIOSFODNN7EXAMPLE", Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
	awsTime  = time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
)

func TestSigV4MatchesAWSPublishedExamples(t *testing.T) {
	const emptyHash = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	cases := []struct {
		name, method, url, payload string
		headers                    map[string]string
		wantAuth                   string
	}{
		{"get with range", "GET", "https://examplebucket.s3.amazonaws.com/test.txt", emptyHash,
			map[string]string{"Range": "bytes=0-9"},
			"AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;range;x-amz-content-sha256;x-amz-date,Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{"put with a dollar in the name", "PUT", "https://examplebucket.s3.amazonaws.com/test$file.text",
			"44ce7dd67c959e0d3524ffac1771dfbba87d2b6b4b4e99e42034a8b803f8b072",
			map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"},
			"AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class,Signature=98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{"get lifecycle", "GET", "https://examplebucket.s3.amazonaws.com/?lifecycle", emptyHash, nil,
			"AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders=host;x-amz-content-sha256;x-amz-date,Signature=fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
	}
	for _, c := range cases {
		req, err := http.NewRequest(c.method, c.url, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range c.headers {
			req.Header.Set(k, v)
		}
		Sign(req, c.payload, awsCreds, "us-east-1", awsTime)
		// AWS prints a space after each comma; the signature, not the spacing, is what the server checks.
		got := strings.ReplaceAll(req.Header.Get("Authorization"), ", ", ",")
		if got != c.wantAuth {
			t.Errorf("%s:\n got %s\nwant %s", c.name, got, c.wantAuth)
		}
	}

	u, _ := url.Parse("https://examplebucket.s3.amazonaws.com/test.txt")
	got := Presign("GET", u, 86400*time.Second, awsCreds, "us-east-1", awsTime, nil)
	want := "https://examplebucket.s3.amazonaws.com/test.txt?X-Amz-Algorithm=AWS4-HMAC-SHA256" +
		"&X-Amz-Credential=AKIAIOSFODNN7EXAMPLE%2F20130524%2Fus-east-1%2Fs3%2Faws4_request&X-Amz-Date=20130524T000000Z" +
		"&X-Amz-Expires=86400&X-Amz-SignedHeaders=host" +
		"&X-Amz-Signature=aeeed9bbccd4d02ee5c0109b86d86835f995330da4c265957d157751f604d404"
	if got != want {
		t.Errorf("presigned:\n got %s\nwant %s", got, want)
	}
}
