package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/manifest"
)

func released(hashes map[string]string) *manifest.Manifest {
	m := &manifest.Manifest{Suite: "v0.20261128.0", Tools: map[string]manifest.Tool{}}
	for tool, hash := range hashes {
		m.Tools[tool] = manifest.Tool{Version: "1.0.0", SourceSHA256: hash}
	}
	return m
}

func TestDecide(t *testing.T) {
	tools := []string{"beta", "alpha"}
	hashes := map[string]string{"alpha": "a1", "beta": "b1"}
	alphaChanged := []string{"alpha: its source changed since release v0.20261128.0, so changes/alpha/<name>.md must be added"}
	for name, c := range map[string]struct {
		added  map[string]bool
		latest *manifest.Manifest
		want   []string
	}{
		"unchanged hash needs no file":        {nil, released(map[string]string{"alpha": "a1", "beta": "b1"}), []string{}},
		"changed hash without a file fails":   {nil, released(map[string]string{"alpha": "a0", "beta": "b1"}), alphaChanged},
		"changed hash with its file passes":   {map[string]bool{"alpha": true}, released(map[string]string{"alpha": "a0", "beta": "b1"}), []string{}},
		"another tool's file does not count":  {map[string]bool{"beta": true}, released(map[string]string{"alpha": "a0", "beta": "b1"}), alphaChanged},
		"a tool the release lacks needs one":  {nil, released(map[string]string{"beta": "b1"}), []string{"alpha: release v0.20261128.0 does not list it, so changes/alpha/<name>.md must be added"}},
		"no release: every tool needs a file": {map[string]bool{"beta": true}, nil, []string{"alpha: there is no release yet, so changes/alpha/<name>.md must be added"}},
		"no release, all files present":       {map[string]bool{"alpha": true, "beta": true}, nil, []string{}},
	} {
		if got := decide(tools, hashes, c.added, c.latest); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestOnlyAddedMarkdownFilesDirectlyUnderChangesToolCount(t *testing.T) {
	names := "changes/map-check/initial.md\nchanges/other/deep/x.md\nchanges/readme.md\nchanges/x/notes.txt\ncmd/map-check/main.go\n"
	got := addedChangeFiles(strings.Split(names, "\n"))
	if want := map[string]bool{"map-check": true}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
}

// releaseServer answers the latest-release call with status and, when OK, a release holding the given assets
// ("{base}" in them is the server's own address); /manifest.json serves a one-tool manifest.
func releaseServer(t *testing.T, status int, assets string) *httptest.Server {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/releases/latest":
			if status != http.StatusOK {
				w.WriteHeader(status)
				return
			}
			w.Write([]byte(`{"tag_name":"v0.1.0","assets":[` + strings.ReplaceAll(assets, "{base}", server.URL) + `]}`))
		case "/manifest.json":
			w.Write([]byte(`{"suite":"v0.1.0","tools":{"map-check":{"version":"1.0.0","source_sha256":"abc"}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestNoReleaseIsNilAndAReleaseGivesItsManifest(t *testing.T) {
	none := releaseServer(t, http.StatusNotFound, "")
	if m, err := latestManifest(none.Client(), none.URL, "o/r", ""); m != nil || err != nil {
		t.Fatalf("no release: %v %v", m, err)
	}
	some := releaseServer(t, http.StatusOK, `{"name":"x.zip","browser_download_url":"{base}/x.zip"},{"name":"manifest.json","browser_download_url":"{base}/manifest.json"}`)
	m, err := latestManifest(some.Client(), some.URL, "o/r", "")
	if err != nil || m.Tools["map-check"].SourceSHA256 != "abc" || m.Suite != "v0.1.0" {
		t.Fatalf("release: %+v %v", m, err)
	}
}

func TestAReleaseWithoutAManifestOrAServerErrorIsAnErrorNotAPass(t *testing.T) {
	bare := releaseServer(t, http.StatusOK, `{"name":"x.zip","browser_download_url":"{base}/x.zip"}`)
	if _, err := latestManifest(bare.Client(), bare.URL, "o/r", ""); err == nil || !strings.Contains(err.Error(), "no manifest.json") {
		t.Errorf("no manifest asset: %v", err)
	}
	down := releaseServer(t, http.StatusInternalServerError, "")
	if _, err := latestManifest(down.Client(), down.URL, "o/r", ""); err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Errorf("server error: %v", err)
	}
}
