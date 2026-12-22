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

// A stop of the service mid-stage leaves received images, and one
// mid-export a flattened checkout. The next start removes exactly those
// before anything is served, and keeps every other file.
func TestAWorkerRemovesTheScratchAStopCutOff(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	host := filepath.Join(dir, "host")
	cutOff := []string{
		filepath.Join(host, "stages", "received-1234"),
		filepath.Join(host, "stages", "received-5678"),
		filepath.Join(host, "exports", "export-1234", "disk.raw"),
		filepath.Join(host, "exports", "export-5678", "disk.raw"),
	}
	kept := []string{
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
		filepath.Join(dir, "teams", "team-1", "host", "journal.jsonl"),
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
	cutOff = append(cutOff, filepath.Join(host, "exports", "export-1234"), filepath.Join(host, "exports", "export-5678"))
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

// A scratch directory that is a link names another directory: nothing is
// removed through it and the machine serves no session.
func TestAWorkerRemovesNothingThroughALinkedScratchDirectory(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"stages", "exports"} {
		dir, elsewhere := t.TempDir(), t.TempDir()
		received, exported := filepath.Join(elsewhere, "received-1234"), filepath.Join(elsewhere, "export-1234", "disk.raw")
		writeScratch(t, received)
		writeScratch(t, exported)
		if err := os.MkdirAll(filepath.Join(dir, "host"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(elsewhere, filepath.Join(dir, "host", name)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := workerScratch(dir); err == nil {
			t.Errorf("host/%s is a link to another directory and the machine went on", name)
		}
		for _, path := range []string{received, exported} {
			if _, err := os.Lstat(path); err != nil {
				t.Errorf("host/%s is a link, and %s behind it was not kept: %v", name, path, err)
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
