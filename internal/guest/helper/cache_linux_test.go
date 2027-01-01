package helper

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"
)

// Tools create and remove directories while the count reads them.
func TestAddedBytesOutlivesDirectoriesRemovedMeanwhile(t *testing.T) {
	root := t.TempDir()
	volume, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = volume.Close() }()
	stop := make(chan struct{})
	var churn sync.WaitGroup
	for i := range 4 {
		churn.Go(func() {
			dir := filepath.Join(root, strconv.Itoa(i))
			for {
				select {
				case <-stop:
					return
				default:
					_ = os.MkdirAll(filepath.Join(dir, "a", "b"), 0o755)
					_ = os.RemoveAll(dir)
				}
			}
		})
	}
	defer churn.Wait()
	defer close(stop)
	for range 2000 {
		if _, err := addedBytes(t.Context(), volume, 0); err != nil {
			t.Fatal(err)
		}
	}
}

// A trim counts what every tool added since the disk was made, and deletes
// only the session's own Go build entries, though the inherited are older.
func TestTrimOwnCountsEveryToolAndSparesInheritedEntries(t *testing.T) {
	root := t.TempDir()
	const entry = 1 << 20
	write := func(name string, age time.Duration) string {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, entry), 0o600); err != nil {
			t.Fatal(err)
		}
		mtime := time.Now().Add(-age)
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		return p
	}
	volume, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = volume.Close() }()
	inherited := write("go-build/ab/inherited-a", 9*time.Hour)
	inheritedMod := write("go-mod/inherited", 9*time.Hour)
	time.Sleep(1100 * time.Millisecond)
	since := time.Now().Unix()
	time.Sleep(100 * time.Millisecond)
	oldest := write("go-build/ab/oldest-a", 5*time.Hour)
	older := write("go-build/ab/older-d", 4*time.Hour)
	newer := write("go-build/cd/newer-a", 3*time.Hour)
	inUse := write("go-build/cd/in-use-d", time.Hour)
	bun := write("bun/pkg/deep/file", 9*time.Hour)
	if err = os.Link(bun, filepath.Join(root, "bun/linked")); err != nil {
		t.Fatal(err)
	}
	trim := func(since int64, keep uint64, want map[string]bool) {
		t.Helper()
		if err := trimOwn(t.Context(), volume, since, keep); err != nil {
			t.Fatal(err)
		}
		for p, kept := range want {
			_, err := os.Lstat(p)
			if exists := !errors.Is(err, fs.ErrNotExist); exists != kept {
				t.Errorf("%s kept = %v after a trim down to %d, want %v", filepath.Base(p), exists, keep, kept)
			}
		}
	}
	// The session added 5 MiB and its directories, a hard link counted once.
	trim(since, 5*entry+entry/2, map[string]bool{oldest: true})
	trim(since, 3*entry+entry/2, map[string]bool{inherited: true, oldest: false, older: false, newer: true, inUse: true, bun: true})
	// Entries in use, inherited ones and other tools' stay whatever the target.
	trim(since, 0, map[string]bool{inherited: true, inheritedMod: true, newer: false, inUse: true, bun: true})
	// On a disk over no cache every entry is the session's own.
	trim(0, 0, map[string]bool{inherited: false, inheritedMod: true, inUse: true, bun: true})
}
