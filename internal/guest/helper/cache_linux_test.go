package helper

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTrimCacheFreesTheOldestEntriesDownToTheTarget(t *testing.T) {
	root := t.TempDir()
	const entry = 1 << 20
	write := func(name string, age time.Duration) string {
		t.Helper()
		p := filepath.Join(root, "go-build", "ab", name)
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
	oldest := write("oldest-a", 5*time.Hour)
	older := write("older-d", 4*time.Hour)
	newer := write("newer-a", 3*time.Hour)
	inUse := write("in-use-d", time.Hour)
	trim := func(used, keep uint64, want map[string]bool) {
		t.Helper()
		if err := trimCache(t.Context(), root, used, keep); err != nil {
			t.Fatal(err)
		}
		for p, kept := range want {
			_, err := os.Stat(p)
			if exists := !errors.Is(err, fs.ErrNotExist); exists != kept {
				t.Errorf("%s kept = %v after a trim of %d bytes in use down to %d, want %v", filepath.Base(p), exists, used, keep, kept)
			}
		}
	}
	// 1.5 entries over the target: the two oldest entries go.
	trim(4*entry, 5*entry/2, map[string]bool{oldest: false, older: false, newer: true, inUse: true})
	trim(2*entry, 2*entry, map[string]bool{newer: true, inUse: true})
	// An entry used in the last 2 hours stays whatever the target.
	trim(2*entry, 0, map[string]bool{newer: false, inUse: true})
}
