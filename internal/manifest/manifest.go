// Package manifest is the shape of manifest.json, the asset every release carries, written by the release job.
// SourceSHA256 is the hash internal/sourcehash gives the tool at the release.
package manifest

import (
	"encoding/json"
	"io"
)

// Manifest describes one release of the suite.
type Manifest struct {
	Suite string          `json:"suite"` // the release tag, e.g. "v0.20261128.0"
	Tools map[string]Tool `json:"tools"` // by tool name, i.e. the folder under cmd/
}

// Tool is one tool as released.
type Tool struct {
	Version      string          `json:"version"`       // the tool's own version (its version.go)
	SourceSHA256 string          `json:"source_sha256"` // internal/sourcehash of the tool at the release
	Files        map[string]File `json:"files"`         // by platform: "windows-amd64", "linux-amd64", "darwin-arm64"
}

// File is one released binary.
type File struct {
	Name   string `json:"name"`   // the release asset's file name
	SHA256 string `json:"sha256"` // of that file
}

// Read parses a manifest.
func Read(r io.Reader) (*Manifest, error) {
	var m Manifest
	if err := json.NewDecoder(r).Decode(&m); err != nil {
		return nil, err
	}
	return &m, nil
}
