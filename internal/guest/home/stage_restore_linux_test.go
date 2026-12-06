package home

import (
	"slices"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// A VM saved while it had a pinned file open for writing, and restored on a
// new service, sends the rest of its rewrite with the handle the old
// service opened, starting at whichever call was in flight. Every call that
// would change the file is stale, the writer's attempt to put the old bytes
// back through the same descriptor is too, and the file stays one whole
// version throughout.
func TestARestoredWriterLeavesThePinnedFileWhole(t *testing.T) {
	rel := pinnedNames[0]
	old, next := madeUp(rel, "old", 300), madeUp(rel, "new", 120)
	pattern := []string{"truncate", "write", "fsync", "put back", "release"}
	for _, first := range pattern[:3] {
		for _, wrote := range []bool{false, true} {
			name := first
			if wrote {
				name += " after a staged write"
			}
			t.Run(name, func(t *testing.T) {
				home := pinnedHome(t)
				b := pinnedVM(t, home)
				a := newServer(pinnedConfig(home), Reserve{MinFree: -1})
				f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
				if wrote {
					f.truncate(0)
					f.write(0, next)
				}
				a.close()
				f.s = pinnedVM(t, home)
				ctx, size := t.Context(), uint64(0)
				steps := map[string]func() int32{
					"truncate": func() int32 {
						r, _ := f.s.Setattr(ctx, &guestpb.HomeSetattrRequest{Path: f.p, Handle: f.h, Size: &size})
						return r.GetErrno()
					},
					"write": func() int32 {
						r, _ := f.s.Write(ctx, &guestpb.HomeWriteRequest{Path: f.p, Handle: f.h, Data: []byte(next)})
						return r.GetErrno()
					},
					"fsync": func() int32 {
						r, _ := f.s.Fsync(ctx, &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
						return r.GetErrno()
					},
					"put back": func() int32 {
						r, _ := f.s.Write(ctx, &guestpb.HomeWriteRequest{Path: f.p, Handle: f.h, Data: []byte(old)})
						return r.GetErrno()
					},
					"release": func() int32 {
						r, _ := f.s.Release(ctx, &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
						return r.GetErrno()
					},
				}
				for _, step := range pattern[slices.Index(pattern, first):] {
					want := unix.ESTALE
					if step == "release" {
						want = 0
					}
					if got := syscall.Errno(steps[step]()); got != want {
						t.Errorf("%s after the restore = %v, want %v", step, got, want)
					}
					expectWhole(t, step+" after the restore", home, rel, b, old)
				}
			})
		}
	}
}
