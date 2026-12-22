//go:build unix

package selfupdate

import (
	"context"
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

func TestLockIsFreeAfterAWaitThatGaveUp(t *testing.T) {
	self := filepath.Join(t.TempDir(), "aether")
	unlock, err := Lock(self, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Lock(self, 100*time.Millisecond); !errors.Is(err, ErrLocked) {
		t.Fatalf("second lock = %v, want it to give up", err)
	}
	unlock()
	unlock, err = Lock(self, 10*time.Second)
	if err != nil {
		t.Fatalf("lock after the holder finished: %v", err)
	}
	unlock()
}

func TestLockFileOpensForItsOwnerAlone(t *testing.T) {
	for name, existing := range map[string]bool{"new": false, "existing": true} {
		t.Run(name, func(t *testing.T) {
			self := filepath.Join(t.TempDir(), "aether")
			path := filepath.Join(filepath.Dir(self), ".aether.update.lock")
			if existing {
				if err := errors.Join(os.WriteFile(path, nil, 0o644), os.Chmod(path, 0o644)); err != nil {
					t.Fatal(err)
				}
			}
			unlock, err := Lock(self, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			defer unlock()
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("lock file = %v, %v; want mode 0600", info, err)
			}
		})
	}
}

// A run as root in a user's directory must leave a lock file that user can
// open.
func TestLockFileMadeByRootGoesToTheDirectorysOwner(t *testing.T) {
	dir := t.TempDir()
	want := os.Geteuid()
	if want == 0 {
		want = 1
		if err := os.Chown(dir, want, -1); err != nil {
			t.Fatal(err)
		}
	}
	wasUID, wasChown := currentUID, chown
	t.Cleanup(func() { currentUID, chown = wasUID, wasChown })
	currentUID = func() uint32 { return 0 }
	given := -1
	chown = func(f *os.File, uid, gid int) error {
		given = uid
		return wasChown(f, uid, gid)
	}
	self := filepath.Join(dir, "aether")
	unlock, err := Lock(self, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	if given != want {
		t.Fatalf("the lock file went to uid %d, want the directory's owner %d", given, want)
	}
	currentUID = func() uint32 { return uint32(want) }
	if unlock, err = Lock(self, time.Minute); err != nil {
		t.Fatalf("lock as the directory's owner: %v", err)
	}
	unlock()
}

func TestLockDoesNotFollowALink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := errors.Join(os.WriteFile(target, nil, 0o644), os.Chmod(target, 0o644), os.Symlink(target, filepath.Join(dir, ".aether.update.lock"))); err != nil {
		t.Fatal(err)
	}
	if _, err := Lock(filepath.Join(dir, "aether"), time.Minute); err == nil {
		t.Fatal("a lock file that is a link was opened")
	}
	if info, err := os.Stat(target); err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("target = %v, %v; want its mode unchanged", info, err)
	}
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

// A process started through a symlink keeps running when the link is
// pointed at a newer build.
func TestInstallAutomaticRefusesABinaryThatMoved(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	was, now, link := filepath.Join(dir, "old"), filepath.Join(dir, "new"), filepath.Join(dir, "aether")
	for _, path := range []string{was, now} {
		if err = os.WriteFile(path, []byte("#!/bin/sh\necho aether v1.0.0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.Symlink(now, link); err != nil {
		t.Fatal(err)
	}
	executable = func() (string, error) { return link, nil }
	t.Cleanup(func() { executable = os.Executable })
	_, err = InstallAutomatic(context.Background(), "http://127.0.0.1:0", was, "v1.1.0")
	if err == nil || !strings.Contains(err.Error(), "is now at "+now) {
		t.Fatalf("InstallAutomatic = %v, want it refused for %s", err, now)
	}
}

func TestTryLockDoesNotWait(t *testing.T) {
	self := filepath.Join(t.TempDir(), "aether")
	unlock, err := Lock(self, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = TryLock(self); !errors.Is(err, ErrLocked) {
		t.Fatalf("TryLock of a held lock = %v, want ErrLocked", err)
	}
	unlock()
	if unlock, err = TryLock(self); err != nil {
		t.Fatalf("TryLock of a free lock = %v", err)
	}
	unlock()
}
