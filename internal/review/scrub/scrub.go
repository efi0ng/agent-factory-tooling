// Package scrub removes secrets' text from whatever the review keeps or shows. A multi-line secret (a private key) is
// removed whole and line by line, since a tool may print it one line at a time.
package scrub

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
)

// Replacement stands where a secret was.
const Replacement = "[key removed]"

// MaxFileBytes and MaxTotalBytes bound what is scrubbed in memory; a record past them cannot be cleared and is not kept.
const (
	MaxFileBytes  = 16 << 20
	MaxTotalBytes = 64 << 20
)

// Clean is a secret as it is matched: without surrounding whitespace.
func Clean(key string) string { return strings.TrimSpace(key) }

// needles are the strings to remove for the secrets: each whole, and the lines of a multi-line one.
func needles(keys []string) [][]byte {
	var out [][]byte
	for _, key := range keys {
		key = Clean(key)
		if key == "" {
			continue
		}
		out = append(out, []byte(key))
		if strings.Contains(key, "\n") {
			for _, line := range strings.Split(key, "\n") {
				if line = strings.TrimSpace(line); len(line) >= 16 && !strings.HasPrefix(line, "-----") {
					out = append(out, []byte(line))
				}
			}
		}
	}
	return out
}

// Bytes is data with every secret removed.
func Bytes(data []byte, keys ...string) []byte {
	for _, n := range needles(keys) {
		data = bytes.ReplaceAll(data, n, []byte(Replacement))
	}
	return data
}

// Text is text with every secret removed.
func Text(text string, keys ...string) string { return string(Bytes([]byte(text), keys...)) }

// Files scrubs a record's files. It fails, giving nothing back, for a record too large to scrub, and checks that no
// secret is left in what it returns.
func Files(files map[string][]byte, keys ...string) (map[string][]byte, error) {
	total := 0
	for name, data := range files {
		total += len(data)
		if len(data) > MaxFileBytes || total > MaxTotalBytes {
			return nil, fmt.Errorf("%s is too large to scrub", name)
		}
	}
	out := make(map[string][]byte, len(files))
	for name, data := range files {
		clean := Bytes(data, keys...)
		for _, n := range needles(keys) {
			if bytes.Contains(clean, n) {
				return nil, errors.New("a secret is still in " + name)
			}
		}
		out[name] = clean
	}
	return out, nil
}
