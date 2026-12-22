//go:build unix

package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLockGivesUpWhileAnotherHoldsIt(t *testing.T) {
	self := filepath.Join(t.TempDir(), "aether")
	unlock, err := Lock(self, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Lock(self, 10*time.Millisecond); !errors.Is(err, ErrLocked) {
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

func TestCheckRootHomeRefusesAnotherUsersHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", "")
	if os.Geteuid() == 0 {
		if err := os.Chown(home, 1, 1); err != nil {
			t.Fatal(err)
		}
	}
	was := currentUID
	currentUID = func() uint32 { return 0 }
	t.Cleanup(func() { currentUID = was })
	if err := CheckRootHome(); err == nil || !strings.Contains(err.Error(), "the home of another user") {
		t.Fatalf("root in another user's home = %v, want it refused", err)
	}
	if entries, err := os.ReadDir(home); err != nil || len(entries) != 0 {
		t.Fatalf("home holds %v (%v), want nothing made", entries, err)
	}
}
