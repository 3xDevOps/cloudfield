package hostfreeze

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHolds(t *testing.T) {
	f, _, _ := newTestFreezer(t)
	if err := f.Hold("run-a", 1, HoldAdmin); err == nil {
		t.Fatal("held before the holds were read")
	}
	if err := f.LoadHolds(); err != nil {
		t.Fatal(err)
	}
	if err := f.Hold("run-a", 1, HoldMemory); err == nil || !strings.Contains(err.Error(), "the host's own") {
		t.Fatalf("the primary set the memory hold: %v", err)
	}
	if err := f.Release("run-a", 1, HoldMemory); err == nil {
		t.Fatal("the primary cleared the memory hold")
	}
	if err := f.Hold("run-a", 1, "later"); err == nil {
		t.Fatal("held for an unknown reason")
	}
	for _, step := range []func() error{
		func() error { return f.Hold("run-a", 2, HoldAdmin) },
		func() error { return f.Brake("run-a", 2, true) },
		func() error { return f.Hold("run-a", 2, HoldAdmin) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if h := f.Of("run-a"); h.Generation != 2 || !slices.Equal(h.Reasons, []string{HoldAdmin, HoldMemory}) {
		t.Fatalf("hold %+v", h)
	}
	if err := f.Hold("run-a", 1, HoldEnded); err == nil || !strings.Contains(err.Error(), "older than its hold") {
		t.Fatalf("an older generation: %v", err)
	}

	info, err := os.Stat(filepath.Join(f.hostDir(), "holds.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("holds.json mode %v", info.Mode().Perm())
	}
	again, err := newFreezer(f.dataDir, filepath.Join(t.TempDir(), "none"), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = again.LoadHolds(); err != nil {
		t.Fatal(err)
	}
	if h := again.Of("run-a"); h.Generation != 2 || !slices.Equal(h.Reasons, []string{HoldAdmin, HoldMemory}) {
		t.Fatalf("hold after a restart %+v", h)
	}

	// The brake clears only its own hold.
	if err := f.Brake("run-a", 2, false); err != nil {
		t.Fatal(err)
	}
	if h := f.Of("run-a"); !slices.Equal(h.Reasons, []string{HoldAdmin}) {
		t.Fatalf("after the brake let go: %+v", h)
	}
	// A newer generation is a new VM: the old one's holds go.
	if err := f.Hold("run-a", 3, HoldUnknown); err != nil {
		t.Fatal(err)
	}
	if h := f.Of("run-a"); h.Generation != 3 || !slices.Equal(h.Reasons, []string{HoldUnknown}) {
		t.Fatalf("hold at a new generation %+v", h)
	}
	if err := f.Release("run-a", 3, HoldUnknown); err != nil {
		t.Fatal(err)
	}
	if h := f.Of("run-a"); len(h.Reasons) != 0 {
		t.Fatalf("hold after the last release %+v", h)
	}
	if err := f.Hold("run-a", 2, HoldUnknown); err == nil {
		t.Fatal("after the last release, took a late hold from an older generation")
	}
}
