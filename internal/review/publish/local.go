package publish

import (
	"context"
	"os"
	"path/filepath"

	"github.com/efi0ng/agent-factory-tooling/internal/review/config"
)

// Local keeps a record on this machine, in a folder under Dir, and pushes nothing anywhere.
type Local struct{ Dir string }

// Publish writes files under Dir/folder. folder is relative; names in files are relative to it.
func (l Local) Publish(_ context.Context, folder string, files map[string][]byte, _ string) error {
	for name, data := range files {
		path := filepath.Join(l.Dir, filepath.FromSlash(folder), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Publisher keeps a record's files in a folder.
type Publisher interface {
	Publish(ctx context.Context, folder string, files map[string][]byte, message string) error
}

// For is the publisher the config asks for: the records branch with a record_ref, else a local folder. With no
// record_ref nothing is pushed.
func For(c config.Config, deployKey string) Publisher {
	if c.Git.RecordRef == "" {
		return Local{Dir: c.RecordDir}
	}
	return Git{RepoURL: c.Git.RepoURL, Ref: c.Git.RecordRef, AuthorName: c.Git.AuthorName, AuthorEmail: c.Git.AuthorEmail, DeployKey: deployKey}
}
