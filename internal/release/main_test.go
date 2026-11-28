package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/efi0ng/agent-factory-tooling/internal/manifest"
	"github.com/efi0ng/agent-factory-tooling/internal/sourcehash"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestPrepareWritesTheVersionAndChangelogDeletesTheChangeFilesAndNumbersTheTag(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "cmd/alpha/version.go"), "package main\n\nconst Version = \"0.0.0\"\n")
	write(t, filepath.Join(root, "cmd/alpha/CHANGELOG.md"), "# alpha changelog\n")
	write(t, filepath.Join(root, "cmd/beta/version.go"), "package main\n\nconst Version = \"2.0.0\"\n")
	write(t, filepath.Join(root, "changes/alpha/initial.md"), "MAJOR\n\nFirst release.\n")
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=t", "-c", "user.email=t@users.noreply.github.com", "commit", "-q", "--allow-empty", "-m", "x"},
		{"tag", "v0.20261128.0"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	message, tagMessage := filepath.Join(t.TempDir(), "msg"), filepath.Join(t.TempDir(), "tag")
	tag, err := prepare(root, "20261128", message, tagMessage)
	if err != nil {
		t.Fatal(err)
	}
	if tag != "v0.20261128.1" {
		t.Errorf("tag %q", tag)
	}
	if got := read(t, filepath.Join(root, "cmd/alpha/version.go")); got != "package main\n\nconst Version = \"1.0.0\"\n" {
		t.Errorf("version.go %q", got)
	}
	if got := read(t, filepath.Join(root, "cmd/alpha/CHANGELOG.md")); got != "# alpha changelog\n\n## 1.0.0\n\nFirst release.\n" {
		t.Errorf("CHANGELOG.md %q", got)
	}
	if got := read(t, filepath.Join(root, "cmd/beta/version.go")); got != "package main\n\nconst Version = \"2.0.0\"\n" {
		t.Errorf("a tool without change files was touched: %q", got)
	}
	if _, err := os.Stat(filepath.Join(root, "changes/alpha/initial.md")); !os.IsNotExist(err) {
		t.Errorf("the change file is still there: %v", err)
	}
	if got := read(t, message); got != "Release v0.20261128.1\n\nalpha 1.0.0\n" {
		t.Errorf("commit message %q", got)
	}
	if got := read(t, tagMessage); got != "agent-factory-tooling v0.20261128.1\n\n## alpha 1.0.0\n\nFirst release.\n" {
		t.Errorf("tag message %q", got)
	}
}

func TestTheManifestNamesEachToolsVersionSourceHashAndBinaries(t *testing.T) {
	root := "../.." // relative, as the workflow passes it
	dist := t.TempDir()
	tools, err := readTools(root)
	if err != nil {
		t.Fatal(err)
	}
	for name := range tools {
		for _, platform := range platforms {
			write(t, filepath.Join(dist, assetName(name, platform)), name+platform)
		}
	}
	var out bytes.Buffer
	if err := writeManifest(root, "v0.20261128.0", dist, &out); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Read(&out)
	if err != nil {
		t.Fatal(err)
	}
	tool, ok := m.Tools["map-check"]
	if m.Suite != "v0.20261128.0" || !ok || len(m.Tools) != len(tools) || tool.Version != tools["map-check"].Version {
		t.Fatalf("got %+v", m)
	}
	abs, _ := filepath.Abs(root)
	if want, err := sourcehash.Tool(abs, "map-check"); err != nil || tool.SourceSHA256 != want {
		t.Errorf("source hash %s, want %s", tool.SourceSHA256, want)
	}
	sum, _ := fileSHA256(filepath.Join(dist, "map-check-linux-amd64"))
	if got := tool.Files["linux-amd64"]; got.Name != "map-check-linux-amd64" || got.SHA256 != sum || len(tool.Files) != 3 {
		t.Errorf("files %+v", tool.Files)
	}
	os.Remove(filepath.Join(dist, "map-check-darwin-arm64"))
	if err := writeManifest(root, "v0.20261128.0", dist, &out); err == nil {
		t.Error("a manifest was written with a binary missing")
	}
}

func TestReadToolsRefusesAMissingOrMalformedVersionGo(t *testing.T) {
	root := t.TempDir()
	write(t, filepath.Join(root, "cmd/alpha/main.go"), "package main\n")
	if _, err := readTools(root); err == nil || !os.IsNotExist(err) {
		t.Errorf("a missing version.go: %v", err)
	}
	write(t, filepath.Join(root, "cmd/alpha/version.go"), "package main\n\nconst Version = 1\n")
	if _, err := readTools(root); err == nil || !strings.Contains(err.Error(), "cmd/alpha/version.go must hold exactly one") {
		t.Errorf("a malformed Version constant: %v", err)
	}
	write(t, filepath.Join(root, "cmd/alpha/version.go"), "package main\n\nconst Version = \"1.0.0\"\n")
	if tools, err := readTools(root); err != nil || tools["alpha"] != (Tool{"1.0.0", ""}) {
		t.Errorf("no CHANGELOG.md reads as empty: %+v, %v", tools, err)
	}
}

func TestOnlyMarkdownFilesDirectlyUnderChangesToolAreChangeFiles(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"changes/alpha/a.md", "changes/readme.md", "changes/alpha/deep/b.md", "changes/alpha/notes.txt"} {
		write(t, filepath.Join(root, name), "PATCH\nx\n")
	}
	changes, err := readChanges(root)
	if err != nil || len(changes) != 1 || len(changes["alpha"]) != 1 || changes["alpha"][0].Name != "a.md" {
		t.Errorf("got %+v, %v", changes, err)
	}
	if changes, err := readChanges(t.TempDir()); err != nil || len(changes) != 0 {
		t.Errorf("no changes folder: %+v, %v", changes, err)
	}
}
