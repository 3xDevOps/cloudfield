package sshd

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"
)

// LoadHostKey reads an existing host key without creating a new identity.
func LoadHostKey(path string) (ssh.Signer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("sshd: read host key %s: %w", path, err)
	}
	signer, err := ssh.ParsePrivateKey(raw)
	if err != nil {
		return nil, fmt.Errorf("sshd: parse host key %s: %w", path, err)
	}
	return signer, nil
}

// LoadOrCreateHostKey loads the server host key from path, generating an
// ed25519 key (OpenSSH format via ssh.MarshalPrivateKey, 0600, directory
// 0700) on first use.
func LoadOrCreateHostKey(path string) (ssh.Signer, error) {
	if signer, err := LoadHostKey(path); !errors.Is(err, os.ErrNotExist) {
		return signer, err
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("sshd: generate host key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		return nil, fmt.Errorf("sshd: marshal host key: %w", err)
	}
	if merr := os.MkdirAll(filepath.Dir(path), 0o700); merr != nil {
		return nil, fmt.Errorf("sshd: create host key dir: %w", merr)
	}
	if werr := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); werr != nil {
		return nil, fmt.Errorf("sshd: write host key %s: %w", path, werr)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("sshd: host key signer: %w", err)
	}
	return signer, nil
}
