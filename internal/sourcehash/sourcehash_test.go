package sourcehash

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func write(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFilesTakeTheModulesOwnSourceExceptVersionTestsAndStandardPackages(t *testing.T) {
	root := t.TempDir()
	entry := func(fields map[string]any) string {
		line, _ := json.Marshal(fields)
		return string(line) + "\n"
	}
	main := map[string]bool{"Main": true}
	listing := entry(map[string]any{"Dir": filepath.Join(root, "cmd", "a"), "Module": main,
		"GoFiles": []string{"main.go", "version.go"}, "IgnoredGoFiles": []string{"x_other.go"}, "EmbedFiles": []string{"CHANGELOG.md", "data.txt"}}) +
		entry(map[string]any{"Dir": filepath.Join(root, "internal", "b"), "Module": main, "GoFiles": []string{"b.go"}, "TestGoFiles": []string{"b_test.go"}}) +
		entry(map[string]any{"Dir": "/go/src/fmt", "Standard": true, "GoFiles": []string{"print.go"}}) +
		entry(map[string]any{"Dir": "/mod/other", "Module": map[string]bool{"Main": false}, "GoFiles": []string{"o.go"}})
	got, err := Files(root, strings.NewReader(listing))
	want := []string{"cmd/a/data.txt", "cmd/a/main.go", "cmd/a/x_other.go", "internal/b/b.go"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestHashDependsOnPathAndContentNotOnTheOrderGiven(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.go", "A")
	write(t, root, "b.go", "B")
	one, _ := Hash(root, []string{"a.go", "b.go"})
	two, _ := Hash(root, []string{"b.go", "a.go"})
	if one != two || len(one) != 64 {
		t.Fatalf("order: %q %q", one, two)
	}
	write(t, root, "b.go", "C")
	if changed, _ := Hash(root, []string{"a.go", "b.go"}); changed == one {
		t.Error("a content change did not change the hash")
	}
	write(t, root, "c.go", "B")
	if renamed, _ := Hash(root, []string{"a.go", "c.go"}); renamed == one {
		t.Error("a different path did not change the hash")
	}
	if _, err := Hash(root, []string{"missing.go"}); err == nil {
		t.Error("a missing file was hashed")
	}
}

// Tool runs the real `go list` on a small module: a change in an imported package changes the hash; one in
// version.go, a test file or an unrelated tool does not; go.mod and go.sum count.
func TestToolHashFollowsImportedPackagesAndIgnoresVersionTestsAndOtherTools(t *testing.T) {
	root := t.TempDir()
	write(t, root, "go.mod", "module example.test/m\n\ngo 1.21\n")
	write(t, root, "cmd/a/main.go", "package main\n\nimport \"example.test/m/internal/b\"\n\nfunc main() { b.B() }\n")
	write(t, root, "cmd/a/version.go", "package main\n\nconst Version = \"1\"\n")
	write(t, root, "cmd/c/main.go", "package main\n\nfunc main() {}\n")
	write(t, root, "internal/b/b.go", "package b\n\nfunc B() {}\n")
	hash := func(tool string) string {
		t.Helper()
		got, err := Tool(root, tool)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := hash("a")
	write(t, root, "cmd/a/version.go", "package main\n\nconst Version = \"2\"\n")
	write(t, root, "cmd/a/main_test.go", "package main\n")
	write(t, root, "cmd/c/main.go", "package main\n\nfunc main() { _ = 1 }\n")
	if after := hash("a"); after != before {
		t.Error("version.go, a test file or another tool changed the hash")
	}
	write(t, root, "internal/b/b.go", "package b\n\nfunc B() { _ = 1 }\n")
	if after := hash("a"); after == before {
		t.Error("a change in an imported package did not change the hash")
	}
	imported := hash("a")
	write(t, root, "go.mod", "module example.test/m\n\ngo 1.21\n\n// a dependency bump\n")
	changedMod := hash("a")
	if changedMod == imported {
		t.Error("a change in go.mod did not change the hash")
	}
	write(t, root, "go.sum", "example.test/dep v1.0.0 h1:x\n")
	if hash("a") == changedMod {
		t.Error("a go.sum did not change the hash")
	}
}
