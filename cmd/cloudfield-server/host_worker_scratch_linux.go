package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/cloudfield-ai/cloudfield/internal/teamkey"
)

// The names os.MkdirTemp and os.CreateTemp give what an export, a stage
// step and a team's stager (hoststage) make while they work.
var (
	exportScratch  = regexp.MustCompile(`^export-[0-9]+$`)
	stageScratch   = regexp.MustCompile(`^received-[0-9]+$`)
	receiveScratch = regexp.MustCompile(`^\.receive-[0-9]+$`)
)

// workerScratch makes the two directories under dir that only this service
// writes: where an export flattens a checkout, and where a stage step
// keeps the images it receives. It first removes what a stop of the
// service cut off there and in each team's staged content, and is run
// before any link opens, so nothing it removes is in use.
func workerScratch(dir string) (exporting, staging string, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = root.Close() }()
	exports, stages := filepath.Join("host", "exports"), filepath.Join("host", "stages")
	for _, scratch := range []string{exports, stages} {
		if _, err = plainDir(root, scratch); err != nil {
			return "", "", err
		}
		if err = root.MkdirAll(scratch, 0o700); err != nil {
			return "", "", err
		}
	}
	if err = clearScratch(root, exports, exportScratch, fs.ModeDir); err != nil {
		return "", "", err
	}
	if err = clearScratch(root, stages, stageScratch, 0); err != nil {
		return "", "", err
	}
	teams, err := plainEntries(root, "teams")
	if err != nil {
		return "", "", err
	}
	for _, team := range teams {
		if !teamkey.Key(team.Name()).Valid() {
			continue
		}
		for _, kind := range []string{"programs", "packs"} {
			if err = clearScratch(root, filepath.Join("teams", team.Name(), "stage", kind), receiveScratch, 0); err != nil {
				return "", "", err
			}
		}
	}
	return filepath.Join(dir, exports), filepath.Join(dir, stages), nil
}

// plainDir says whether rel is there under root, and is an error when a
// part of it is no directory: through a link, a removal would reach
// another directory.
func plainDir(root *os.Root, rel string) (bool, error) {
	at := ""
	for part := range strings.SplitSeq(rel, string(filepath.Separator)) {
		at = filepath.Join(at, part)
		info, err := root.Lstat(at)
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !info.IsDir() {
			return false, fmt.Errorf("host serve: %s is not a directory, so what a stop left under it is not removed", filepath.Join(root.Name(), at))
		}
	}
	return true, nil
}

// plainEntries lists rel under root, and nothing when it is not there.
func plainEntries(root *os.Root, rel string) ([]fs.DirEntry, error) {
	if there, err := plainDir(root, rel); err != nil || !there {
		return nil, err
	}
	dir, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	entries, err := dir.ReadDir(-1)
	return entries, errors.Join(err, dir.Close())
}

// clearScratch removes the entries of rel under root that are of type
// kind and named as made names them, which is all the one writer of such
// names makes there. Every other entry is kept.
func clearScratch(root *os.Root, rel string, made *regexp.Regexp, kind fs.FileMode) error {
	entries, err := plainEntries(root, rel)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Type() != kind || !made.MatchString(entry.Name()) {
			continue
		}
		if err = root.RemoveAll(filepath.Join(rel, entry.Name())); err != nil {
			return fmt.Errorf("host serve: remove what a stop left in %s: %w", filepath.Join(root.Name(), rel), err)
		}
	}
	return nil
}
