package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/manifest"
	"github.com/efi0ng/agent-factory-tooling/internal/sourcehash"
)

// platforms are the release targets, as manifest.json names them (<os>-<arch>).
var platforms = []string{"windows-amd64", "linux-amd64", "darwin-arm64"}

// assetName is the release asset of tool for platform: map-check-windows-amd64.exe, map-check-linux-amd64, ...
func assetName(tool, platform string) string {
	if strings.HasPrefix(platform, "windows-") {
		return tool + "-" + platform + ".exe"
	}
	return tool + "-" + platform
}

// build compiles every tool for every platform into dist.
func build(root, dist string) error {
	if dist == "" {
		return fmt.Errorf("build needs --dist")
	}
	names, err := toolNames(root)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dist, 0o755); err != nil {
		return err
	}
	for _, name := range names {
		for _, platform := range platforms {
			goos, goarch, _ := strings.Cut(platform, "-")
			out, err := filepath.Abs(filepath.Join(dist, assetName(name, platform)))
			if err != nil {
				return err
			}
			cmd := exec.Command("go", "build", "-trimpath", "-o", out, "./cmd/"+name)
			cmd.Dir = root
			cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
			cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
			if err := cmd.Run(); err != nil {
				return fmt.Errorf("building %s for %s: %w", name, platform, err)
			}
		}
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	sum := sha256.New()
	if _, err := io.Copy(sum, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// writeManifest writes manifest.json for suite: each tool's version, source hash and binaries in dist.
func writeManifest(root, suite, dist string, w io.Writer) error {
	if suite == "" || dist == "" {
		return fmt.Errorf("manifest needs --suite and --dist")
	}
	root, err := filepath.Abs(root) // sourcehash takes package paths relative to it
	if err != nil {
		return err
	}
	tools, err := readTools(root)
	if err != nil {
		return err
	}
	m := manifest.Manifest{Suite: suite, Tools: map[string]manifest.Tool{}}
	for name, tool := range tools {
		hash, err := sourcehash.Tool(root, name)
		if err != nil {
			return err
		}
		files := map[string]manifest.File{}
		for _, platform := range platforms {
			asset := assetName(name, platform)
			sum, err := fileSHA256(filepath.Join(dist, asset))
			if err != nil {
				return err
			}
			files[platform] = manifest.File{Name: asset, SHA256: sum}
		}
		m.Tools[name] = manifest.Tool{Version: tool.Version, SourceSHA256: hash, Files: files}
	}
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(out, '\n'))
	return err
}
