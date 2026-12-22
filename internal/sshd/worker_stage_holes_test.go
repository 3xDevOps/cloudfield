//go:build linux

package sshd_test

import (
	"bytes"
	"context"
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"
)

// allocated is the bytes the regular files under dir take on its disk.
func allocated(t *testing.T, dir string) (total int64) {
	t.Helper()
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		info, err := d.Info()
		if err == nil {
			total += info.Sys().(*syscall.Stat_t).Blocks * 512
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return total
}

// An image that is mostly zeros takes only its data's room at the worker,
// both where the worker's end holds it before the commit and where the
// provider keeps it after, and is kept with every byte it was sent with.
func TestStageKeepsAnImagesZerosAsHoles(t *testing.T) {
	t.Parallel()
	s := newStageTrial(t)
	s.view(t, s.row)
	s.admit(t, nil)
	const size = 64 << 20
	state := make([]byte, size)
	copy(state[9<<20+5:], "data in the middle")
	copy(state[40<<20:], bytes.Repeat([]byte("a megabyte of data "), 1<<20/19))

	if before := allocated(t, s.end.scratch) + allocated(t, s.data); before != 0 {
		t.Fatalf("the worker holds %d bytes before any stage", before)
	}
	// The second time the fence is asked, the worker's end holds the
	// whole image and has kept none of it.
	var held, length int64
	checks := &stageChecks{}
	w := s.worker(checks)
	w.check = func(ctx context.Context) error {
		if err := checks.check(ctx); err != nil || checks.count() != 2 {
			return err
		}
		held = allocated(t, s.end.scratch)
		files, err := filepath.Glob(filepath.Join(s.end.scratch, "received-*"))
		if err != nil || len(files) != 1 {
			t.Errorf("the worker's end holds %q, %v", files, err)
			return err
		}
		var info syscall.Stat_t
		err = syscall.Stat(files[0], &info)
		length = info.Size
		return err
	}
	if err := w.Stage(t.Context(), stageDst, stageRestore(state)); err != nil {
		t.Fatal(err)
	}
	if length != size || held == 0 || held > 4<<20 {
		t.Fatalf("before the commit the worker's end held an image of %d bytes in %d on disk, want %d bytes in at most 4 MiB", length, held, size)
	}
	if kept := s.staged(t); !bytes.Equal(kept, state) {
		t.Fatalf("the worker keeps %d bytes of state, want the %d sent", len(kept), size)
	}
	s.nothingHeld(t)
	if after := allocated(t, s.data); after == 0 || after > 4<<20 {
		t.Fatalf("an image of %d bytes with 2 MiB of data takes %d bytes at the worker", size, after)
	}
}
