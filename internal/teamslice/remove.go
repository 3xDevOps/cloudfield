package teamslice

import (
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"syscall"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// Removal is what RemoveTeam did. Deleted holds names of top-level entries
// of the team's folder. Quarantined holds each kept entry as it is named
// in quarantine: a name this removal alone has, a slash, and the entry's
// name. A caller keeps it whole and gives it back to DeleteQuarantined.
type Removal struct {
	Deleted     []string
	Quarantined []string
}

// RemoveTeam clears team key's folder under dataDir once its VMs and slice
// are gone. receipt reports whether the team's server has confirmed that
// the bytes of one top-level entry are durable elsewhere. An entry with a
// receipt is deleted. Any other, an entry nobody has a record of included,
// is moved to the folder's quarantine: kept, and no longer where a VM's
// disks are looked for. Each call that keeps anything keeps it under a
// name no other call has or will have, so an entry named like one kept
// before neither replaces it nor answers to its receipt, however late that
// comes. The folder is removed when nothing is quarantined.
//
// A failure leaves what was not reached in place, and a second call goes
// on from there under a name of its own.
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
	generation := ""
	for _, e := range entries {
		name := e.Name()
		if name == quarantineDir {
			continue
		}
		if receipt(name) {
			if err = root.RemoveAll(name); err != nil {
				return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
			}
			done.Deleted = append(done.Deleted, name)
			continue
		}
		if generation == "" {
			if generation, err = newGeneration(root); err != nil {
				return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
			}
		}
		if err := root.Rename(name, filepath.Join(quarantineDir, generation, name)); err != nil {
			// Remove takes only a folder that is empty: this removal's
			// when it has moved nothing, then quarantine's.
			_ = root.Remove(filepath.Join(quarantineDir, generation))
			_ = root.Remove(quarantineDir)
			return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
		}
		done.Quarantined = append(done.Quarantined, generation+"/"+name)
	}
	dropEmpty(root, quarantineDir)
	_ = root.Remove(quarantineDir)
	if _, err := root.Lstat(quarantineDir); errors.Is(err, fs.ErrNotExist) {
		if err := os.Remove(dir); err != nil {
			return done, fmt.Errorf("team slice: remove team %s: %w", key, err)
		}
	}
	return done, nil
}

// newGeneration makes the quarantine folder of one removal in the team
// folder root and returns its name, which no removal before had and none
// after will have.
func newGeneration(root *os.Root) (string, error) {
	if err := root.Mkdir(quarantineDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	name := rand.Text()
	// Mkdir fails on a name that is there, so no removal joins another's.
	if err := root.Mkdir(filepath.Join(quarantineDir, name), 0o700); err != nil {
		return "", err
	}
	return name, nil
}

// dropEmpty removes the folders in dir of root that hold nothing: a
// removal stopped before its first move leaves one. Remove takes only an
// empty folder, so one that holds anything stays.
func dropEmpty(root *os.Root, dir string) {
	entries, _ := fs.ReadDir(root.FS(), dir)
	for _, e := range entries {
		if e.IsDir() {
			_ = root.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

// Quarantined lists what team key has in quarantine under dataDir, each
// as Removal.Quarantined names it.
func Quarantined(dataDir string, key teamkey.Key) ([]string, error) {
	dir, err := Dir(dataDir, key)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(filepath.Join(dir, quarantineDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("team slice: %w", err)
	}
	defer func() { _ = root.Close() }()
	generations, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("team slice: %w", err)
	}
	var names []string
	for _, g := range generations {
		if !g.IsDir() {
			continue
		}
		entries, err := fs.ReadDir(root.FS(), g.Name())
		if err != nil {
			return nil, fmt.Errorf("team slice: %w", err)
		}
		for _, e := range entries {
			names = append(names, g.Name()+"/"+e.Name())
		}
	}
	return names, nil
}

// DeleteQuarantined deletes one quarantined entry of team key, named as
// Quarantined lists it, for which a receipt has since come. It removes the
// team's folder with the last one.
func DeleteQuarantined(dataDir string, key teamkey.Key, entry string) error {
	names, err := Quarantined(dataDir, key)
	if err != nil {
		return err
	}
	// entry is matched against the names read, so it is one entry of one
	// removal and no other path.
	if !slices.Contains(names, entry) {
		return fmt.Errorf("team slice: team %s has no quarantined %q", key, entry)
	}
	dir, _ := Dir(dataDir, key)
	quarantine := filepath.Join(dir, quarantineDir)
	root, err := os.OpenRoot(quarantine)
	if err != nil {
		return fmt.Errorf("team slice: %w", err)
	}
	defer func() { _ = root.Close() }()
	if err := root.RemoveAll(filepath.FromSlash(entry)); err != nil {
		return fmt.Errorf("team slice: %w", err)
	}
	dropEmpty(root, ".")
	// Remove fails on a folder that is not empty, so other quarantined
	// entries, and a team that has come back to this machine, keep theirs.
	for _, d := range []string{filepath.Join(quarantine, path.Dir(entry)), quarantine, dir} {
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
