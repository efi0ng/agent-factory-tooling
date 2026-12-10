package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"strings"

	"github.com/efi0ng/agent-factory-tooling/internal/secretfile"
)

// signingKey is the key that signs job tokens. With a configured file it is read from there, and made (mode 0600)
// when the file is missing, so a restart of serve keeps every live token good. With none it is new at each start.
func (a *app) signingKey(configured string) (ed25519.PrivateKey, error) {
	if configured == "" {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		return priv, err
	}
	path := secretfile.Paths(configured, a.environ, a.home)[0]
	priv, err := readSigningKey(path)
	if errors.Is(err, fs.ErrNotExist) {
		return makeSigningKey(path)
	}
	return priv, err
}

func readSigningKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return nil, usageErr("the token key file %s cannot be read", path)
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, usageErr("the token key file %s does not hold a key", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// makeSigningKey writes a new seed with O_EXCL, so two starts at once end up with one key.
func makeSigningKey(path string) (ed25519.PrivateKey, error) {
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return readSigningKey(path)
	}
	if err != nil {
		return nil, usageErr("the token key file %s cannot be made", path)
	}
	_, werr := f.WriteString(base64.StdEncoding.EncodeToString(seed) + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(path)
		return nil, usageErr("the token key file %s cannot be written", path)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
