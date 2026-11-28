// changecheck fails a pull request that changes a tool's source without adding a change file for it.
//
// For each tool (a folder under cmd/) it hashes the tool's source (internal/sourcehash) and compares the result
// with the source_sha256 in the latest release's manifest.json. A tool whose hash differs, or that the release does
// not list, or any tool when there is no release yet, needs a file changes/<tool>/<name>.md added by the pull request.
//
//	go run ./internal/changecheck --repo OWNER/NAME --base origin/main
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/efi0ng/agent-factory-tooling/internal/manifest"
	"github.com/efi0ng/agent-factory-tooling/internal/sourcehash"
)

func main() {
	root := flag.String("root", ".", "repository root")
	repo := flag.String("repo", os.Getenv("GITHUB_REPOSITORY"), "OWNER/NAME, whose latest release is compared with")
	base := flag.String("base", "", "the ref the pull request is compared with, e.g. origin/main")
	flag.Parse()
	if *repo == "" || *base == "" {
		fmt.Fprintln(os.Stderr, "usage: changecheck --repo OWNER/NAME --base REF [--root DIR]")
		os.Exit(2)
	}
	problems, err := run(*root, *repo, *base)
	if err != nil {
		fmt.Fprintln(os.Stderr, "changecheck:", err)
		os.Exit(2)
	}
	for _, problem := range problems {
		fmt.Println("changecheck:", problem)
	}
	fmt.Printf("changecheck: %d problem(s)\n", len(problems))
	if len(problems) > 0 {
		os.Exit(1)
	}
}

// run gathers the facts at the edge (disk, git, the network) and decides.
func run(root, repo, base string) ([]string, error) {
	root, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(root, "cmd"))
	if err != nil {
		return nil, err
	}
	var tools []string
	hashes := map[string]string{}
	for _, entry := range entries {
		if entry.IsDir() {
			tools = append(tools, entry.Name())
			if hashes[entry.Name()], err = sourcehash.Tool(root, entry.Name()); err != nil {
				return nil, err
			}
		}
	}
	diff, err := exec.Command("git", "-C", root, "diff", "--name-only", "--diff-filter=A", base+"...HEAD").Output()
	if err != nil {
		return nil, fmt.Errorf("git diff against %s failed: %w", base, err)
	}
	latest, err := latestManifest(&http.Client{Timeout: 30 * time.Second}, "https://api.github.com", repo, os.Getenv("GITHUB_TOKEN"))
	if err != nil {
		return nil, err
	}
	return decide(tools, hashes, addedChangeFiles(strings.Split(string(diff), "\n")), latest), nil
}

// addedChangeFiles are the tools that have a new file changes/<tool>/<name>.md among the added files.
func addedChangeFiles(added []string) map[string]bool {
	tools := map[string]bool{}
	for _, name := range added {
		parts := strings.Split(strings.TrimSpace(name), "/")
		if len(parts) == 3 && parts[0] == "changes" && strings.HasSuffix(parts[2], ".md") {
			tools[parts[1]] = true
		}
	}
	return tools
}

// decide names each tool that needs a change file and has none. latest is nil when there is no release yet.
func decide(tools []string, hashes map[string]string, added map[string]bool, latest *manifest.Manifest) []string {
	sorted := append([]string(nil), tools...)
	sort.Strings(sorted)
	problems := []string{}
	for _, tool := range sorted {
		if added[tool] {
			continue
		}
		released, listed := manifest.Tool{}, false
		if latest != nil {
			released, listed = latest.Tools[tool]
		}
		switch {
		case latest == nil:
			problems = append(problems, fmt.Sprintf("%s: there is no release yet, so changes/%s/<name>.md must be added", tool, tool))
		case !listed:
			problems = append(problems, fmt.Sprintf("%s: release %s does not list it, so changes/%s/<name>.md must be added", tool, latest.Suite, tool))
		case released.SourceSHA256 != hashes[tool]:
			problems = append(problems, fmt.Sprintf("%s: its source changed since release %s, so changes/%s/<name>.md must be added", tool, latest.Suite, tool))
		}
	}
	return problems
}

// latestManifest is the manifest.json of the repository's latest release, or nil when it has no release.
// token (optional) only raises GitHub's rate limit.
func latestManifest(client *http.Client, api, repo, token string) (*manifest.Manifest, error) {
	reply, err := get(client, api+"/repos/"+repo+"/releases/latest", token)
	if err != nil {
		return nil, err
	}
	defer reply.Body.Close()
	if reply.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if reply.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("latest release of %s: HTTP %d", repo, reply.StatusCode)
	}
	var release struct {
		TagName string `json:"tag_name"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(reply.Body).Decode(&release); err != nil {
		return nil, err
	}
	for _, asset := range release.Assets {
		if asset.Name != "manifest.json" {
			continue
		}
		file, err := get(client, asset.URL, "")
		if err != nil {
			return nil, err
		}
		defer file.Body.Close()
		if file.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("manifest.json of %s: HTTP %d", release.TagName, file.StatusCode)
		}
		return readManifest(file.Body)
	}
	return nil, fmt.Errorf("release %s has no manifest.json asset", release.TagName)
}

func readManifest(r io.Reader) (*manifest.Manifest, error) {
	m, err := manifest.Read(r)
	if err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	return m, nil
}

func get(client *http.Client, url, token string) (*http.Response, error) {
	request, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	return client.Do(request)
}
