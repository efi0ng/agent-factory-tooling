// Package publish pushes a run's record to a branch of the project's repository, as a folder of files, with git.
package publish

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// Git pushes records. DeployKey is the repository's deploy key (its text); it is written to a private temporary file
// for the push and removed after, and named only by path in git's ssh command.
type Git struct {
	RepoURL, Ref, AuthorName, AuthorEmail string
	DeployKey                             string
	Tries                                 int // pushes attempted when another record lands first (default 3)
}

// SSHCommand is git's ssh command for a key file. Git runs it through a POSIX shell, which eats the backslashes of a
// Windows path and splits one with a space: the path goes in with forward slashes, in single quotes.
func SSHCommand(keyFile string) string {
	path := strings.ReplaceAll(keyFile, `\`, "/")
	return "ssh -i '" + strings.ReplaceAll(path, "'", `'\''`) + "' -o IdentitiesOnly=yes -o StrictHostKeyChecking=accept-new"
}

// Publish adds files under folder on the ref and pushes. folder is relative; names in files are relative to it.
func (g Git) Publish(ctx context.Context, folder string, files map[string][]byte, message string) error {
	work, err := os.MkdirTemp("", "review-publish-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	keyFile := filepath.Join(work, "deploy_key")
	if err := os.WriteFile(keyFile, []byte(strings.TrimRight(g.DeployKey, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	env := append(os.Environ(), "GIT_SSH_COMMAND="+SSHCommand(keyFile))
	repo := filepath.Join(work, "repo")
	git := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", repo, "-c", "user.name=" + g.AuthorName, "-c", "user.email=" + g.AuthorEmail}, args...)...)
		cmd.Env = env
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	clone := exec.CommandContext(ctx, "git", "clone", "-q", "--depth", "1", "--branch", g.Ref, g.RepoURL, repo)
	clone.Env = env
	if out, err := clone.CombinedOutput(); err != nil {
		return fmt.Errorf("git clone: %w: %s", err, strings.TrimSpace(string(out)))
	}
	for name, data := range files {
		path := filepath.Join(repo, filepath.FromSlash(folder), filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	if err := git("add", "-A", "--", folder); err != nil {
		return err
	}
	if err := git("commit", "-q", "-m", message); err != nil {
		return err
	}
	tries := g.Tries
	if tries == 0 {
		tries = 3
	}
	var last error
	for i := 0; i < tries; i++ {
		if last = git("push", "-q", "origin", "HEAD:refs/heads/"+g.Ref); last == nil {
			return nil
		}
		if err := git("pull", "-q", "--rebase", "origin", g.Ref); err != nil {
			return errors.Join(last, err)
		}
	}
	return last
}
