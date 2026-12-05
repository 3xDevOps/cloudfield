package api

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// ErrNotConnected means the member has saved no key.
var ErrNotConnected = errors.New("linear: no key saved")

// ErrConnected is PutNew's refusal of a member who has saved a key.
var ErrConnected = errors.New("linear: a key is saved")

// Dir is where the server keeps members' keys under dataDir. Nothing under
// it is mounted into a container or passed to an agent.
func Dir(dataDir string) string { return filepath.Join(dataDir, "linear") }

// Keys keeps one 0600 file per member in a 0700 directory, outside
// aether.db. Every write of a member's key holds that member's lock.
type Keys struct {
	dir   string
	mu    sync.Mutex
	locks map[domain.MemberID]*sync.Mutex
}

func NewKeys(dir string) *Keys { return &Keys{dir: dir} }

// lock takes member's lock and returns its unlock.
func (k *Keys) lock(member domain.MemberID) (unlock func()) {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[domain.MemberID]*sync.Mutex{}
	}
	l := k.locks[member]
	if l == nil {
		l = &sync.Mutex{}
		k.locks[member] = l
	}
	k.mu.Unlock()
	l.Lock()
	return l.Unlock
}

func (k *Keys) path(member domain.MemberID) (string, error) {
	name := string(member)
	if name == "" || name == "." || name == ".." || filepath.Base(name) != name {
		return "", fmt.Errorf("linear: invalid member id %q", member)
	}
	return filepath.Join(k.dir, name+".key"), nil
}

// Get returns ErrNotConnected for a member with no key.
func (k *Keys) Get(member domain.MemberID) (string, error) {
	path, err := k.path(member)
	if err != nil {
		return "", err
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", ErrNotConnected
	}
	if err != nil {
		return "", fmt.Errorf("linear: read key of member %s: %w", member, err)
	}
	return strings.TrimSpace(string(raw)), nil
}

func (k *Keys) Put(member domain.MemberID, key string) error {
	defer k.lock(member)()
	return k.put(member, key)
}

// PutNew is Put for a member with no key; ErrConnected for one with a key.
func (k *Keys) PutNew(member domain.MemberID, key string) error {
	defer k.lock(member)()
	switch _, err := k.Get(member); {
	case err == nil:
		return ErrConnected
	case !errors.Is(err, ErrNotConnected):
		return err
	}
	return k.put(member, key)
}

func (k *Keys) put(member domain.MemberID, key string) error {
	path, err := k.path(member)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(k.dir, 0o700); err != nil {
		return fmt.Errorf("linear: create directory: %w", err)
	}
	if err = os.Chmod(k.dir, 0o700); err != nil {
		return fmt.Errorf("linear: protect directory: %w", err)
	}
	// CreateTemp opens the file 0600, so the key is never readable by
	// another user, not even before the rename.
	tmp, err := os.CreateTemp(k.dir, ".write-*")
	if err != nil {
		return fmt.Errorf("linear: write key of member %s: %w", member, err)
	}
	_, err = tmp.WriteString(key + "\n")
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return fmt.Errorf("linear: write key of member %s: %w", member, err)
	}
	return nil
}

// Delete returns ErrNotConnected for a member with no key.
func (k *Keys) Delete(member domain.MemberID) error {
	path, err := k.path(member)
	if err != nil {
		return err
	}
	defer k.lock(member)()
	err = os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return ErrNotConnected
	}
	if err != nil {
		return fmt.Errorf("linear: delete key of member %s: %w", member, err)
	}
	return nil
}
