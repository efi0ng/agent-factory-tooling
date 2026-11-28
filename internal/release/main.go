// release makes a release of the suite; .github/workflows/release.yml runs it.
//
//	go run ./internal/release prepare --date YYYYMMDD --message FILE --tag-message FILE
//
// raises each tool that has change files by the largest of them (cmd/<tool>/version.go holds the last released
// version, "0.0.0" before the first), moves the notes into cmd/<tool>/CHANGELOG.md under the new version, deletes the
// change files, writes the commit and tag messages, and prints the tag: v0.YYYYMMDD.N, N one more than that day's
// highest existing tag, from 0.
//
//	go run ./internal/release build --dist DIR
//
// builds every tool for each platform (CGO_ENABLED=0, -trimpath) into DIR as <tool>-<os>-<arch>[.exe]. Run it in a
// clean checkout of the tag with DIR outside it, so build info carries the tag as the suite version.
//
//	go run ./internal/release manifest --suite TAG --dist DIR
//
// prints manifest.json for the binaries in DIR (internal/manifest).
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		fail(2, "usage: release prepare|build|manifest ...")
	}
	flags := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	root := flags.String("root", ".", "repository root")
	var err error
	switch os.Args[1] {
	case "prepare":
		date := flags.String("date", "", "the UTC date, YYYYMMDD")
		message := flags.String("message", "", "file to write the commit message to")
		tagMessage := flags.String("tag-message", "", "file to write the tag message to")
		flags.Parse(os.Args[2:])
		if *message == "" || *tagMessage == "" {
			fail(2, "prepare needs --message and --tag-message")
		}
		var tag string
		if tag, err = prepare(*root, *date, *message, *tagMessage); err == nil {
			fmt.Println(tag)
		}
	case "build":
		dist := flags.String("dist", "", "directory for the binaries, outside the checkout")
		flags.Parse(os.Args[2:])
		err = build(*root, *dist)
	case "manifest":
		suite := flags.String("suite", "", "the release tag")
		dist := flags.String("dist", "", "directory holding the binaries")
		flags.Parse(os.Args[2:])
		err = writeManifest(*root, *suite, *dist, os.Stdout)
	default:
		fail(2, "unknown command "+os.Args[1])
	}
	if err != nil {
		fail(1, err.Error())
	}
}

func fail(code int, message string) {
	fmt.Fprintln(os.Stderr, "release:", message)
	os.Exit(code)
}

// toolNames are the folders under cmd/.
func toolNames(root string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(root, "cmd"))
	if err != nil {
		return nil, err
	}
	var names []string
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	return names, nil
}

// readTools reads each tool's version.go and CHANGELOG.md (missing: empty).
func readTools(root string) (map[string]Tool, error) {
	names, err := toolNames(root)
	if err != nil {
		return nil, err
	}
	tools := map[string]Tool{}
	for _, name := range names {
		source, err := os.ReadFile(filepath.Join(root, "cmd", name, "version.go"))
		if err != nil {
			return nil, err
		}
		version, err := readVersion(string(source))
		if err != nil {
			return nil, fmt.Errorf("cmd/%s/%w", name, err)
		}
		changelog, err := os.ReadFile(filepath.Join(root, "cmd", name, "CHANGELOG.md"))
		if err != nil && !os.IsNotExist(err) {
			return nil, err
		}
		tools[name] = Tool{Version: version, Changelog: string(changelog)}
	}
	return tools, nil
}

// readChanges reads changes/<tool>/*.md.
func readChanges(root string) (map[string][]Change, error) {
	paths, err := filepath.Glob(filepath.Join(root, "changes", "*", "*.md"))
	if err != nil {
		return nil, err
	}
	changes := map[string][]Change{}
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		tool := filepath.Base(filepath.Dir(path))
		changes[tool] = append(changes[tool], Change{Name: filepath.Base(path), Content: string(content)})
	}
	return changes, nil
}

// prepare gathers the facts (files and tags), lets Plan decide and writes the result.
func prepare(root, date, messageFile, tagMessageFile string) (string, error) {
	tools, err := readTools(root)
	if err != nil {
		return "", err
	}
	changes, err := readChanges(root)
	if err != nil {
		return "", err
	}
	out, err := exec.Command("git", "-C", root, "tag", "--list", "v0.*").Output()
	if err != nil {
		return "", fmt.Errorf("git tag --list: %w", err)
	}
	release, err := Plan(tools, changes, date, strings.Fields(string(out)))
	if err != nil {
		return "", err
	}
	for name, raised := range release.Tools {
		dir := filepath.Join(root, "cmd", name)
		source, err := os.ReadFile(filepath.Join(dir, "version.go"))
		if err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, "version.go"), []byte(writeVersion(string(source), raised.Version)), 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(dir, "CHANGELOG.md"), []byte(raised.Changelog), 0o644); err != nil {
			return "", err
		}
		for _, change := range changes[name] {
			if err := os.Remove(filepath.Join(root, "changes", name, change.Name)); err != nil {
				return "", err
			}
		}
	}
	if err := os.WriteFile(messageFile, []byte(release.CommitMessage()), 0o644); err != nil {
		return "", err
	}
	return release.Tag, os.WriteFile(tagMessageFile, []byte(release.TagMessage()), 0o644)
}
