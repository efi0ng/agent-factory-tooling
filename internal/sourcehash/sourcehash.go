// Package sourcehash computes the source hash of a tool: the value the release manifest records and the change-file
// check compares, so both must come from here.
//
// The hash covers the tool's main package and every other package of this module that it imports, found with
// `go list -deps`. For each of those packages the files taken are its .go files (not _test.go), including the ones a
// build constraint leaves out on this platform, its cgo, C, header and assembly files, and the files it embeds, minus
// every file named version.go or CHANGELOG.md (a version bump or a changelog entry is not a change of the tool).
// The digest is sha256 over the files sorted by their path relative to the module root (slash separators, byte
// order), each written as: path, NUL, content, NUL. Content is the bytes on disk: the repository stores LF only
// (.gitattributes), so a checkout on any platform hashes alike. go.mod, go.sum and the Go toolchain are not hashed.
package sourcehash

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// moduleFiles are the module's dependency files, hashed when present (go.sum is absent without dependencies).
var moduleFiles = []string{"go.mod", "go.sum"}

// ignored are base names left out of the hash.
var ignored = map[string]bool{"version.go": true, "CHANGELOG.md": true}

type listed struct {
	Dir            string
	Standard       bool
	Module         *struct{ Main bool }
	GoFiles        []string
	CgoFiles       []string
	CFiles         []string
	HFiles         []string
	SFiles         []string
	IgnoredGoFiles []string
	EmbedFiles     []string
}

// Files reads the output of `go list -deps -json` run in root and returns the files to hash, as paths relative to
// root with slash separators, sorted.
func Files(root string, listing io.Reader) ([]string, error) {
	seen := map[string]bool{}
	decoder := json.NewDecoder(listing)
	for {
		var pkg listed
		if err := decoder.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("reading go list output: %w", err)
		}
		if pkg.Standard || pkg.Module == nil || !pkg.Module.Main {
			continue
		}
		rel, err := filepath.Rel(root, pkg.Dir)
		if err != nil {
			return nil, err
		}
		var names []string
		for _, group := range [][]string{pkg.GoFiles, pkg.CgoFiles, pkg.CFiles, pkg.HFiles, pkg.SFiles, pkg.IgnoredGoFiles, pkg.EmbedFiles} {
			names = append(names, group...)
		}
		for _, name := range names {
			file := path.Join(filepath.ToSlash(rel), filepath.ToSlash(name))
			if !ignored[path.Base(file)] && !strings.HasSuffix(file, "_test.go") {
				seen[file] = true
			}
		}
	}
	files := make([]string, 0, len(seen))
	for file := range seen {
		files = append(files, file)
	}
	sort.Strings(files)
	return files, nil
}

// Hash is the digest of the given files (relative to root, as Files returns them).
func Hash(root string, files []string) (string, error) {
	sorted := append([]string(nil), files...)
	sort.Strings(sorted)
	sum := sha256.New()
	for _, file := range sorted {
		content, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		if err != nil {
			return "", err
		}
		sum.Write([]byte(file))
		sum.Write([]byte{0})
		sum.Write(content)
		sum.Write([]byte{0})
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// Tool is the source hash of cmd/<tool> in the module at root.
func Tool(root, tool string) (string, error) {
	cmd := exec.Command("go", "list", "-deps", "-json", "./cmd/"+tool)
	cmd.Dir = root
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("go list for %s: %w\n%s", tool, err, errs.String())
	}
	files, err := Files(root, &out)
	if err != nil {
		return "", err
	}
	for _, name := range moduleFiles {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			files = append(files, name)
		}
	}
	return Hash(root, files)
}
