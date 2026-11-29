package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"path"
	"strconv"
	"strings"
)

// git runs git in root and returns its output without the final newline.
func git(root string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", root}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// tree lists the files of a commit or ref as name -> blob id.
func tree(root, ref string) (map[string]string, error) {
	out, err := git(root, "ls-tree", "-r", ref)
	if err != nil {
		return nil, err
	}
	files := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		meta, name, ok := strings.Cut(line, "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		files[name] = fields[len(fields)-1]
	}
	return files, nil
}

// countedBlobs is the blob id of every counted file at commit.
func countedBlobs(root, commit string, patterns []string) (map[string]string, error) {
	files, err := tree(root, commit)
	if err != nil {
		return nil, err
	}
	for name := range files {
		if !counted(patterns, name) {
			delete(files, name)
		}
	}
	return files, nil
}

func sameFiles(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, blob := range a {
		if b[name] != blob {
			return false
		}
	}
	return true
}

type record struct {
	file   string
	fields map[string]string // the top-level string fields
}

func (r record) holds(where map[string]string) bool {
	for key, want := range where {
		if got, ok := r.fields[key]; !ok || got != want {
			return false
		}
	}
	return true
}

func (r record) describe() string {
	if id := r.fields["run_id"]; id != "" {
		return r.file + " (run " + id + ")"
	}
	return r.file
}

// readRecords reads, without a checkout, every file of ref that matches glob and holds a JSON object. A file that is
// not one is not a record.
func readRecords(root, ref, glob string) ([]record, error) {
	files, err := tree(root, ref)
	if err != nil {
		return nil, err
	}
	names := []string{}
	for name := range files {
		if ok, _ := path.Match(glob, name); ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	cmd := exec.Command("git", "-C", root, "cat-file", "--batch")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		for _, name := range names {
			fmt.Fprintln(stdin, files[name])
		}
		stdin.Close()
	}()
	reader := bufio.NewReader(stdout)
	records := []record{}
	for _, name := range names {
		header, err := reader.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		parts := strings.Fields(header)
		if len(parts) != 3 {
			return nil, fmt.Errorf("git cat-file said %q for %s", strings.TrimSpace(header), name)
		}
		size, err := strconv.Atoi(parts[2])
		if err != nil {
			return nil, err
		}
		body := make([]byte, size+1) // the content and the newline after it
		if _, err := io.ReadFull(reader, body); err != nil {
			return nil, fmt.Errorf("reading %s: %w", name, err)
		}
		var raw map[string]any
		if json.Unmarshal(body[:size], &raw) != nil {
			continue
		}
		fields := map[string]string{}
		for key, value := range raw {
			if text, ok := value.(string); ok {
				fields[key] = text
			}
		}
		records = append(records, record{file: name, fields: fields})
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return records, nil
}
