package helper

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

func TestHelperMountTargetsStayUntilTheLastRemoval(t *testing.T) {
	run := t.TempDir()
	dir := filepath.Join(run, "shared", "files")
	system := (&countedSlots{}).system()
	system.place = func(_ context.Context, table *slots, s *slot) error {
		s.rec.Files = []slotFile{{Path: filepath.Join(dir, "name")}}
		return table.placeTargets(s, run, slotView{Binds: []viewBind{{Target: dir}}})
	}
	system.clear = func(_ context.Context, table *slots, s *slot) error {
		return table.releaseTargets(s, run)
	}
	table, err := newSlots(t.TempDir(), nil, slotCheckouts, system)
	if err != nil {
		t.Fatal(err)
	}
	a := parkedHelper(t, table, "a", "one")
	b := parkedHelper(t, table, "b", "two")
	if err = table.remove(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if info, statErr := os.Stat(dir); statErr != nil || !info.IsDir() {
		t.Fatalf("the second helper's target after the first removal: %v, %v", info, statErr)
	}
	if err = table.remove(t.Context(), b); err != nil {
		t.Fatal(err)
	}
	if entries, readErr := os.ReadDir(run); readErr != nil || len(entries) != 0 {
		t.Fatalf("after both removals /run holds %v, %v", entries, readErr)
	}
}

func TestHelperMountTargetsShareAMissingParent(t *testing.T) {
	run := t.TempDir()
	table := &slots{}
	a, b := &slot{}, &slot{}
	var starts sync.WaitGroup
	for s, name := range map[*slot]string{a: "one", b: "two"} {
		starts.Go(func() {
			if err := table.takeTarget(s, run, filepath.Join(run, "shared", name), 0o755); err != nil {
				t.Error(err)
			}
		})
	}
	starts.Wait()
	if err := table.releaseTargets(a, run); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(filepath.Join(run, "shared")); err != nil || len(entries) != 1 || entries[0].Name() != "two" {
		t.Fatalf("after the first removal the shared parent holds %v, %v", entries, err)
	}
	if err := table.releaseTargets(b, run); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(run, "shared")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the shared parent after the last removal: %v", err)
	}
}

func TestHelperMountTargetsKeepSessionChanges(t *testing.T) {
	run := t.TempDir()
	table, s := &slots{}, &slot{}
	for _, name := range []string{"used", "replaced", "gone", "parent/child"} {
		if err := table.takeTarget(s, run, filepath.Join(run, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(run, "used/file"), []byte("session"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(run, "gone")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"replaced", "parent"} {
		path := filepath.Join(run, name)
		if err := os.Rename(path, path+".old"); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(run, "replaced"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("parent.old", filepath.Join(run, "parent")); err != nil {
		t.Fatal(err)
	}
	if err := table.releaseTargets(s, run); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"used/file", "replaced", "parent.old/child"} {
		if _, err := os.Stat(filepath.Join(run, name)); err != nil {
			t.Errorf("the session lost %s: %v", name, err)
		}
	}
	if len(table.targets) != 0 {
		t.Errorf("still held after removal: %v", table.targets)
	}
}

func TestHelperMountTargetsAfterAPartialPlacement(t *testing.T) {
	run, outside := t.TempDir(), t.TempDir()
	table, s := &slots{}, &slot{}
	dir := filepath.Join(run, "files")
	missing := filepath.Join(outside, "missing")
	s.rec.Files = []slotFile{{Path: filepath.Join(dir, "name")}}
	view := slotView{
		Binds: []viewBind{{Target: dir}, {Target: dir + "/nested"}, {Target: run + "/mask/git"}, {Target: missing}},
		Masks: []string{run + "/mask"},
	}
	for range 2 {
		if err := table.placeTargets(s, run, view); !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), missing) {
			t.Fatalf("placement with a missing target outside /run: %v", err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("the VM's mount target holds %v, %v", entries, err)
	}
	if err := table.releaseTargets(s, run); err != nil {
		t.Fatal(err)
	}
	for _, root := range []string{run, outside} {
		if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
			t.Fatalf("after removal %s holds %v, %v", root, entries, err)
		}
	}
}

func TestHelperMountTargetReportsReadOnly(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err = w.Write([]byte{startMarker}); err != nil {
		t.Fatal(err)
	}
	var stderr strings.Builder
	execFailed(w, targetError(&stderr, "/run/files", &os.PathError{Op: "mkdir", Path: "/run/files", Err: unix.EROFS}))
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	if err = trampolineResult(r); !errors.Is(err, unix.EROFS) {
		t.Fatalf("a missing mount target on the read-only VM: %v", err)
	}
	if got := stderr.String(); got != "start in the helper: make /run/files: mkdir /run/files: read-only file system\n" {
		t.Fatalf("a missing mount target on stderr: %q", got)
	}
}
