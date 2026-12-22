//go:build unix

package selfupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockGivesUpWhileAnotherHoldsIt(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", "")
	unlock, err := Lock(time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Lock(10 * time.Millisecond); err == nil || !strings.Contains(err.Error(), "another update still held") {
		t.Fatalf("second lock = %v, want it to give up", err)
	}
	unlock()
}

func TestCheckSoleOwnerRefusesAnotherUsersBinary(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	self := filepath.Join(dir, "aether")
	if err := os.WriteFile(self, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	top := soleOwnerTop
	soleOwnerTop = dir
	t.Cleanup(func() { soleOwnerTop = top })
	if err := CheckSoleOwner(self); err != nil {
		t.Fatal(err)
	}
	was := currentUID
	currentUID = func() uint32 { return was() + 1 }
	t.Cleanup(func() { currentUID = was })
	if err := CheckSoleOwner(self); err == nil || !strings.Contains(err.Error(), "belongs to another user") {
		t.Fatalf("another user's binary = %v, want it refused", err)
	}
}

func TestListsGrantIgnoresDenials(t *testing.T) {
	const line = "drwxr-x---+ 40 me  staff  1280 Dec 22 10:00 /Users/me\n"
	for entries, want := range map[string]bool{
		"":                                 false,
		" 0: group:everyone deny delete\n": false,
		" 0: user:other allow add_file\n":  true,
		" 0: group:everyone deny delete\n 1: user:other inherited allow write\n": true,
	} {
		if got := listsGrant(line + entries); got != want {
			t.Errorf("listsGrant(%q) = %v, want %v", entries, got, want)
		}
	}
}
