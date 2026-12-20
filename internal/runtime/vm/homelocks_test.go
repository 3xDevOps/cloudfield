package vm

import (
	"fmt"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// The marker is <VM directory>/home-locks, written by the VM's monitor as
// the unit's own user with mode 600; only a frozen VM's is read, and only
// one that a symlink, another owner or a mode open to others has not
// replaced.
func TestHoldsHomeLockReadsTheMarkerOfAFrozenVMOnly(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	unit := rec.UnitID
	rec.UnitID = os.Geteuid()
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	dir := h.engine.dir("run-a")
	path := filepath.Join(dir, "home-locks")
	write := func(data string) {
		t.Helper()
		_ = os.Remove(path)
		if werr := os.WriteFile(path, []byte(data), 0o600); werr != nil {
			t.Fatal(werr)
		}
	}
	expect := func(what string, want, fails bool) {
		t.Helper()
		held, herr := h.engine.holdsHomeLock("run-a")
		if held != want || (herr != nil) != fails {
			t.Fatalf("%s: holds = %v, %v; want %v, an error %v", what, held, herr, want, fails)
		}
	}

	write("1")
	expect("a marker saying held while the VM runs", false, false)
	if froze, ferr := h.engine.freeze("run-a"); !froze || ferr != nil {
		t.Fatalf("freeze = %v, %v", froze, ferr)
	}
	expect("a frozen VM's marker saying held", true, false)
	write("0")
	expect("a frozen VM's marker saying none", false, false)
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	expect("no marker and no file service", false, false)
	if err = os.WriteFile(filepath.Join(dir, homeSocket), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	expect("no marker beside the file service's socket", false, true)

	write("2")
	expect("a marker that says neither", false, true)
	other := filepath.Join(t.TempDir(), "held")
	if err = os.WriteFile(other, []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(other, path); err != nil {
		t.Fatal(err)
	}
	expect("a symlink in the marker's place", false, true)
	if err = os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err = syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	pipe := make(chan error, 1)
	go func() {
		held, perr := h.engine.holdsHomeLock("run-a")
		if perr == nil {
			perr = fmt.Errorf("holds = %v and no error", held)
		} else {
			perr = nil
		}
		pipe <- perr
	}()
	select {
	case perr := <-pipe:
		if perr != nil {
			t.Fatalf("a named pipe in the marker's place: %v", perr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a named pipe in the marker's place: the read did not return within 5s")
	}
	write("1")
	if err = os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	expect("a marker others can read", false, true)
	if err = os.Chmod(path, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(dir, 0o730); err != nil {
		t.Fatal(err)
	}
	expect("a VM directory its group can write", false, true)
	if err = os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec.UnitID = os.Geteuid() + 1
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	expect("a marker of another user than the unit's", false, true)
	rec.UnitID = os.Geteuid()
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	expect("the marker as the monitor writes it", true, false)

	// A monitor killed with a lock held leaves its marker saying so; its
	// unit, gone, is frozen no more, and the next start removes the marker.
	if err = h.engine.stop(t.Context(), "run-a", 0); err != nil {
		t.Fatal(err)
	}
	if rec, err = h.engine.load("run-a"); err != nil {
		t.Fatal(err)
	}
	rec.UnitID = unit
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	write("1")
	expect("the marker of a VM whose unit has gone", false, false)
	if err = h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("after a new start the last monitor's marker = %v, want it removed", err)
	}
}
