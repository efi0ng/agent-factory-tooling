package rest_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/provider/rest"
)

// Claim: an answer whose body is cut off (200 headers, then a hang until the caller's deadline) or empty where the
// caller needs a body is an error, never "success with nothing": the pool reads an empty list as "no pods" and would
// forget and remove pods in use.
func TestABodyCutOffByTheDeadlineOrMissingIsAnError(t *testing.T) {
	hang := func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	empty := func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }
	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		want    func(error) bool
	}{
		"cut off": {hang, func(err error) bool { return errors.Is(err, context.DeadlineExceeded) }},
		"empty":   {empty, func(err error) bool { return strings.Contains(err.Error(), "answered GET /x with nothing") }},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			var out map[string]any
			status, err := rest.New(srv.URL, "key", "Fake").Do(ctx, http.MethodGet, "/x", nil, &out)
			if err == nil || !tc.want(err) {
				t.Fatalf("Do returned status %d, error %v", status, err)
			}
		})
	}
}
