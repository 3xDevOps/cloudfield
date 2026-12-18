package teamslice

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/3xDevOps/cloudfield/internal/teamkey"
)

// Removal is what RemoveTeam did, by the names of the top-level entries of
// the team's folder.
type Removal struct {
	Deleted     []string
	Quarantined []string
}

// RemoveTeam clears team key's folder under dataDir once its VMs and slice
// are gone. receipt reports whether the team's server has confirmed that
// the bytes of one top-level entry are durable elsewhere. An entry with a
// receipt is deleted. Any other, an entry nobody has a record of included,
// is moved to the folder's quarantine: kept, and no longer where a VM's
// disks are looked for. The folder is removed when nothing is quarantined.
//
// A failure leaves what was not reached in place, and a second call goes
// on from there.
func RemoveTeam(dataDir string, key teamkey.Key, receipt func(entry string) bool) (Removal, error) {
	var done Removal
	dir, err := Dir(dataDir, key)
	if err != nil {
		return done, err
	}
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return done, nil
	}
	if err != nil {
		return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
	}
	for _, e := range entries {
		name := e.Name()
		if name == quarantineDir {
			continue
		}
		if receipt(name) {
			if err := root.RemoveAll(name); err != nil {
				return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
			}
			done.Deleted = append(done.Deleted, name)
			continue
		}
		if err := root.MkdirAll(quarantineDir, 0o700); err != nil {
			return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
		}
		// A name already quarantined is from an earlier removal: neither
		// may replace the other.
		target := filepath.Join(quarantineDir, name)
		if _, err := root.Lstat(target); err == nil {
			return done, fmt.Errorf("team slice: remove team %s: %s is already quarantined", key, name)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
		}
		if err := root.Rename(name, target); err != nil {
			return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
		}
		done.Quarantined = append(done.Quarantined, name)
	}
	if _, err := root.Lstat(quarantineDir); errors.Is(err, fs.ErrNotExist) {
		if err := os.Remove(dir); err != nil {
			return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
		}
	}
	return done, nil
}

// Quarantined lists what team key has in quarantine under dataDir.
func Quarantined(dataDir string, key teamkey.Key) ([]string, error) {
	dir, err := Dir(dataDir, key)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(filepath.Join(dir, quarantineDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("team slice: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names, nil
}

// DeleteQuarantined deletes one quarantined entry of team key, for which a
// receipt has since come. It removes the team's folder with the last one.
func DeleteQuarantined(dataDir string, key teamkey.Key, entry string) error {
	names, err := Quarantined(dataDir, key)
	if err != nil {
		return err
	}
	// entry is matched against the names read, so it cannot be a path.
	if !slices.Contains(names, entry) {
		return fmt.Errorf("team slice: team %s has no quarantined %q", key, entry)
	}
	dir, _ := Dir(dataDir, key)
	root, err := os.OpenRoot(filepath.Join(dir, quarantineDir))
	if err != nil {
		return fmt.Errorf("team slice: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.RemoveAll(entry); err != nil {
		return fmt.Errorf("team slice: %w", err)
	}
	// Remove fails on a folder that is not empty, so other quarantined
	// entries, and a team that has come back to this machine, keep theirs.
	for _, d := range []string{filepath.Join(dir, quarantineDir), dir} {
		if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			if errors.Is(err, syscall.ENOTEMPTY) {
				return nil
			}
			return fmt.Errorf("team slice: %w", err)
		}
	}
	return nil
}

// DeleteTeam deletes everything of team key under dataDir, quarantine
// included. It is for the deletion of the team itself.
func DeleteTeam(dataDir string, key teamkey.Key) error {
	dir, err := Dir(dataDir, key)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("team slice: delete team %s: %w", key, err)
	}
	return nil
}
