package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func writeScratch(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("left"), 0o600); err != nil {
		t.Fatal(err)
	}
}

const scratchTeam = "tabcdefgh2345"

// A stop of the service mid-stage leaves received images and, in a team's
// staged content, a pack or program not yet whole, and one mid-export a
// flattened checkout. The next start removes exactly those, by the names
// their writers give them, before anything is served, and keeps every
// other file.
func TestAWorkerRemovesTheScratchAStopCutOff(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	state := filepath.Join(dir, "teams", scratchTeam, "disks", "state")
	cutOff := []string{
		filepath.Join(host, "stages", "received-1234"),
		filepath.Join(host, "stages", "received-5678"),
		filepath.Join(host, "exports", "export-1234", "disk.raw"),
		filepath.Join(host, "exports", "export-5678", "disk.raw"),
		filepath.Join(state, ".environment-1234", "base.raw"),
		filepath.Join(state, ".environment-1234", "program.raw"),
	}
	stage := filepath.Join(dir, "teams", scratchTeam, "stage")
	cutOff = append(cutOff, filepath.Join(stage, "packs", ".receive-1234"), filepath.Join(stage, "programs", ".receive-5678"))
	kept := []string{
		filepath.Join(state, ".environment-12.bak", "base.raw"),
		filepath.Join(state, ".environment-5678"),
		filepath.Join(state, "run-a", "1", "environment", "base.raw"),
		filepath.Join(dir, "teams", "not-a-team", "disks", "state", ".environment-1234", "base.raw"),
		filepath.Join(stage, "packs", "0123abcd.pack"),
		filepath.Join(stage, "programs", "0123abcd.raw"),
		filepath.Join(stage, "packs", ".receive-notes"),
		filepath.Join(stage, "packs", ".receive-1234.pack"),
		filepath.Join(stage, "packs", ".receive-99", "inside"),
		filepath.Join(stage, "packs", "received-1234"),
		filepath.Join(stage, "other", ".receive-1234"),
		filepath.Join(stage, ".receive-1234"),
		filepath.Join(dir, "teams", scratchTeam, ".receive-1234"),
		filepath.Join(dir, "teams", scratchTeam, "host", "packs", ".receive-1234"),
		filepath.Join(dir, "teams", "not-a-team", "stage", "packs", ".receive-1234"),
		filepath.Join(dir, "teams", ".receive-1234"),
		filepath.Join(host, "stages", "received-notes"),
		filepath.Join(host, "stages", "received-1234.raw"),
		filepath.Join(host, "stages", ".receive-1234"),
		filepath.Join(host, "exports", "export-old", "disk.raw"),
		filepath.Join(host, "exports", "export-1234.bak", "disk.raw"),
		filepath.Join(host, "stages", "notes"),
		filepath.Join(host, "stages", "received-dir", "inside"),
		filepath.Join(host, "stages", "export-1234"),
		filepath.Join(host, "exports", "notes"),
		filepath.Join(host, "exports", "export-file"),
		filepath.Join(host, "exports", "other", "disk.raw"),
		filepath.Join(host, "exports", "received-1234"),
		filepath.Join(host, "staged", "team-1", "run-1.json"),
		filepath.Join(host, "attempts.json"),
		filepath.Join(host, "kept-apart.json"),
		filepath.Join(host, "releases", "run-1.json"),
		filepath.Join(dir, "teams", scratchTeam, "host", "journal.jsonl"),
		filepath.Join(dir, "received-1234"),
		filepath.Join(dir, "export-1234", "disk.raw"),
	}
	for _, path := range slices.Concat(cutOff, kept) {
		writeScratch(t, path)
	}
	// A link by a staged image's name is no file a stage step made.
	outside := filepath.Join(t.TempDir(), "outside")
	writeScratch(t, outside)
	link := filepath.Join(host, "stages", "received-link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	kept = append(kept, outside, link)

	exporting, staging, err := workerScratch(dir)
	if err != nil {
		t.Fatal(err)
	}
	if exporting != filepath.Join(host, "exports") || staging != filepath.Join(host, "stages") {
		t.Fatalf("scratch is %s and %s", exporting, staging)
	}
	cutOff = append(cutOff, filepath.Join(host, "exports", "export-1234"), filepath.Join(host, "exports", "export-5678"), filepath.Join(state, ".environment-1234"))
	for _, path := range cutOff {
		if _, err = os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s was left by a stop and is still there: %v", path, err)
		}
	}
	for _, path := range kept {
		if _, err = os.Lstat(path); err != nil {
			t.Errorf("%s is not scratch of a stage or an export and was not kept: %v", path, err)
		}
	}
}

// A directory on the way to scratch that is a link names another
// directory: nothing is removed through it and the machine serves no
// session.
func TestAWorkerRemovesNothingThroughALinkedDirectory(t *testing.T) {
	t.Parallel()
	team := filepath.Join("teams", scratchTeam)
	for _, linked := range []string{
		"host", filepath.Join("host", "stages"), filepath.Join("host", "exports"),
		"teams", team, filepath.Join(team, "stage"), filepath.Join(team, "stage", "packs"), filepath.Join(team, "stage", "programs"),
		filepath.Join(team, "disks"), filepath.Join(team, "disks", "state"),
	} {
		dir := t.TempDir()
		for _, left := range []string{
			filepath.Join("host", "stages", "received-1234"),
			filepath.Join("host", "exports", "export-1234", "disk.raw"),
			filepath.Join(team, "stage", "packs", ".receive-1234"),
			filepath.Join(team, "stage", "programs", ".receive-1234"),
			filepath.Join(team, "disks", "state", ".environment-1234", "base.raw"),
		} {
			writeScratch(t, filepath.Join(dir, left))
		}
		elsewhere := filepath.Join(t.TempDir(), "elsewhere")
		if err := os.Rename(filepath.Join(dir, linked), elsewhere); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, filepath.Join(dir, linked)); err != nil {
			t.Fatal(err)
		}
		var behind []string
		err := filepath.WalkDir(elsewhere, func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr == nil && !entry.IsDir() {
				behind = append(behind, path)
			}
			return walkErr
		})
		if err != nil || len(behind) == 0 {
			t.Fatalf("%s holds %d files: %v", linked, len(behind), err)
		}
		if _, _, err = workerScratch(dir); err == nil {
			t.Errorf("%s is a link to another directory and the machine went on", linked)
		}
		for _, path := range behind {
			if _, err = os.Lstat(path); err != nil {
				t.Errorf("%s is a link, and %s behind it was not kept: %v", linked, path, err)
			}
		}
	}
}

// Scratch that cannot be removed stops the start: no link opens over it.
func TestAWorkerStopsOnScratchItCannotRemove(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		t.Skip("root removes entries of a directory it may not write")
	}
	dir := t.TempDir()
	held := filepath.Join(dir, "host", "exports", "export-1234")
	writeScratch(t, filepath.Join(held, "disk.raw"))
	if err := os.Chmod(held, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(held, 0o700) })
	if _, _, err := workerScratch(dir); err == nil {
		t.Fatal("an export's scratch could not be removed and the machine went on")
	}
}
