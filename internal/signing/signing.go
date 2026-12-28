// Package signing keeps each member's commit signing key in the server's
// data directory, which no container mounts, and lends it to the member's
// runs and environment through a read-only SSH agent.
package signing

import (
	"context"
	"crypto/ed25519"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
)

type Service struct {
	keys    string
	sockets string
	homes   *memberhome.Manager

	keyMu sync.Mutex

	mu        sync.Mutex
	closed    bool
	listeners map[domain.MemberID]*net.UnixListener
	conns     map[net.Conn]struct{}
	wg        sync.WaitGroup
}

// New keeps one private key per member in keys, which nothing mounts, and
// one agent socket directory per member in sockets.
func New(keys, sockets string, homes *memberhome.Manager) (*Service, error) {
	s := &Service{
		keys: keys, sockets: sockets, homes: homes,
		listeners: make(map[domain.MemberID]*net.UnixListener), conns: make(map[net.Conn]struct{}),
	}
	for _, d := range []string{keys, sockets} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("signing: create %s: %w", d, err)
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return nil, fmt.Errorf("signing: set mode on %s: %w", d, err)
		}
	}
	return s, nil
}

// Key returns the member's private signing key, or nil when they have none.
func (s *Service) Key(member domain.MemberID) ([]byte, error) {
	path, err := s.keyPath(member)
	if err != nil {
		return nil, err
	}
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("signing: read the key for %q: %w", member, err)
	}
	return key, nil
}

// Ensure returns the member's public key line, generating the key on first
// call. It points the home's git at it, so commits in the member's
// containers sign through the agent, and then writes the public half to
// ~/.ssh/cloudfield_signing.pub.
func (s *Service) Ensure(ctx context.Context, member domain.MemberID, identity domain.GitIdentity) (string, error) {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	key, err := s.Key(member)
	if err != nil {
		return "", err
	}
	if key == nil {
		if key, err = generate(member); err != nil {
			return "", err
		}
		if err = s.store(member, key); err != nil {
			return "", err
		}
	}
	line, err := publicLine(key, member)
	if err != nil {
		return "", err
	}
	if err := s.homes.ConfigureGit(ctx, member, identity, line); err != nil {
		return "", err
	}
	if err := s.homes.WriteSigningPublicKey(member, line); err != nil {
		return "", err
	}
	return line, nil
}

// Remove deletes the member's private key and stops their agent. Removing a
// key that does not exist is a successful no-op.
func (s *Service) Remove(member domain.MemberID) error {
	path, err := s.keyPath(member)
	if err != nil {
		return err
	}
	if err := s.StopAgent(member); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("signing: remove the key for %q: %w", member, err)
	}
	return nil
}

// Archive moves the member's key to dest and reports whether they had one.
// Their agent keeps its socket, so a container already planned with it
// still starts if the key comes back; StopAgent ends it for good.
func (s *Service) Archive(member domain.MemberID, dest string) (bool, error) {
	path, err := s.keyPath(member)
	if err != nil {
		return false, err
	}
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	err = os.Rename(path, dest)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("signing: archive the key for %q: %w", member, err)
	}
	return true, nil
}

// Unarchive moves a key Archive moved to src back.
func (s *Service) Unarchive(member domain.MemberID, src string) error {
	path, err := s.keyPath(member)
	if err != nil {
		return err
	}
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if err := os.Rename(src, path); err != nil {
		return fmt.Errorf("signing: restore the key for %q from %s: %w", member, src, err)
	}
	return nil
}

// ConfigureGit rewrites the identity in the home's .gitconfig of a member
// who has a key. Without one there are no signing settings to keep in step,
// so the home is left alone.
func (s *Service) ConfigureGit(ctx context.Context, member domain.MemberID, identity domain.GitIdentity) error {
	line, err := s.PublicLine(member)
	if err != nil || line == "" {
		return err
	}
	return s.homes.ConfigureGit(ctx, member, identity, line)
}

// PublicLine is the public key line git hands ssh-keygen for member's
// signing key, or "" when the member has no key.
func (s *Service) PublicLine(member domain.MemberID) (string, error) {
	key, err := s.Key(member)
	if err != nil || key == nil {
		return "", err
	}
	return publicLine(key, member)
}

func (s *Service) store(member domain.MemberID, key []byte) error {
	path, err := s.keyPath(member)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(s.keys, ".tmp-")
	if err != nil {
		return fmt.Errorf("signing: store the key for %q: %w", member, err)
	}
	_, err = f.Write(key)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("signing: store the key for %q: %w", member, err)
	}
	return syncDir(s.keys)
}

func (s *Service) keyPath(member domain.MemberID) (string, error) {
	name := string(member)
	if name == "" || strings.HasPrefix(name, ".") || filepath.Base(name) != name {
		return "", fmt.Errorf("signing: invalid member ID %q", member)
	}
	return filepath.Join(s.keys, name), nil
}

func generate(member domain.MemberID) ([]byte, error) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return nil, fmt.Errorf("signing: generate the key for %q: %w", member, err)
	}
	block, err := ssh.MarshalPrivateKey(priv, comment(member))
	if err != nil {
		return nil, fmt.Errorf("signing: encode the key for %q: %w", member, err)
	}
	return pem.EncodeToMemory(block), nil
}

func publicLine(key []byte, member domain.MemberID) (string, error) {
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		return "", fmt.Errorf("signing: parse the key for %q: %w", member, err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))) + " " + comment(member), nil
}

func comment(member domain.MemberID) string { return "cloudfield " + string(member) }

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("signing: sync %s: %w", dir, err)
	}
	err = d.Sync()
	if closeErr := d.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("signing: sync %s: %w", dir, err)
	}
	return nil
}
