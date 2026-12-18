package artifact

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// OpenLocal opens one controller's private artifact directory. A restore
// missing its key must never silently replace the key of an existing store.
func OpenLocal(dataDir string) (*Folder, error) {
	path := filepath.Join(dataDir, "artifact.key")
	dir := filepath.Join(dataDir, "artifacts")
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, statErr := os.Lstat(dir); statErr == nil {
			return nil, errors.New("artifact: restore artifact.key with the artifacts directory")
		} else if !errors.Is(statErr, fs.ErrNotExist) {
			return nil, statErr
		}
		if err := createKey(dataDir, path); err != nil {
			return nil, fmt.Errorf("artifact: create controller key: %w", err)
		}
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("artifact: read controller key: %w", err)
	}
	if len(raw) != 32 {
		return nil, errors.New("artifact: invalid controller key")
	}
	return Open(dir, "local", [32]byte(raw))
}

func createKey(dir, path string) error {
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".artifact-key-")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	_, err = f.Write(key[:])
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	return syncDir(dir)
}
