package home

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// measuredVM is one VM's service over home on a data filesystem of 100 GiB
// with free bytes free; its reserve is 5 GiB.
type measuredVM struct {
	*server
	free   atomic.Uint64
	during func()
}

func newMeasuredVM(t *testing.T, home string) *measuredVM {
	t.Helper()
	m := &measuredVM{server: newServer(pinnedConfig(home), Reserve{Dir: "/data", MinFree: 0})}
	t.Cleanup(m.close)
	m.free.Store(50 << 30)
	m.space.measure = func(string) (disk.Usage, error) {
		if fn := m.during; fn != nil {
			m.during = nil
			fn()
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: m.free.Load()}, nil
	}
	return m
}

// next makes the next check of the reserve read the filesystem again, and
// run fn inside that reading.
func (m *measuredVM) next(fn func()) {
	m.space.mu.Lock()
	defer m.space.mu.Unlock()
	m.space.read, m.during = time.Time{}, fn
}

// meanwhile runs fn in another goroutine and waits for it long enough to
// finish, unless it waits for a lock its caller holds.
func meanwhile(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
	}
	return done
}

func errnoIs(t *testing.T, what string, got int32, want syscall.Errno) {
	t.Helper()
	if syscall.Errno(got) != want {
		t.Errorf("%s = %v, want %v", what, syscall.Errno(got), want)
	}
}

// A stage stays within maxStaged: a write, an append, a write far past the
// end and a size set through the handle or by path that would take it past
// are refused with EFBIG, and the file stays whole.
func TestAStagedPinnedFileNeverGrowsPastItsLimit(t *testing.T) {
	rel := pinnedNames[0]
	old := madeUp(rel, "old", 300)
	past := uint64(maxStaged + 1)
	for name, tc := range map[string]struct {
		flags int
		grow  func(f *pinnedFile) int32
	}{
		"a write past the limit": {unix.O_WRONLY, func(f *pinnedFile) int32 {
			f.truncate(maxStaged)
			r, _ := f.s.Write(f.t.Context(), &guestpb.HomeWriteRequest{Path: f.p, Handle: f.h, Offset: maxStaged - 1, Data: []byte("xy")})
			return r.GetErrno()
		}},
		"an append past the limit": {unix.O_WRONLY | unix.O_APPEND, func(f *pinnedFile) int32 {
			f.truncate(maxStaged)
			r, _ := f.s.Write(f.t.Context(), &guestpb.HomeWriteRequest{Path: f.p, Handle: f.h, Data: []byte("x")})
			return r.GetErrno()
		}},
		"a write far past the end": {unix.O_WRONLY, func(f *pinnedFile) int32 {
			r, _ := f.s.Write(f.t.Context(), &guestpb.HomeWriteRequest{Path: f.p, Handle: f.h, Offset: 1 << 40, Data: []byte("x")})
			return r.GetErrno()
		}},
		"a size set through the handle": {unix.O_WRONLY, func(f *pinnedFile) int32 {
			r, _ := f.s.Setattr(f.t.Context(), &guestpb.HomeSetattrRequest{Path: f.p, Handle: f.h, Size: &past})
			return r.GetErrno()
		}},
		"a size set by path": {unix.O_WRONLY, func(f *pinnedFile) int32 {
			r, _ := f.s.Setattr(f.t.Context(), &guestpb.HomeSetattrRequest{Path: f.p, Size: &past})
			return r.GetErrno()
		}},
	} {
		t.Run(name, func(t *testing.T) {
			home := pinnedHome(t)
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			f := openPinned(t, a, pinnedShare(rel), tc.flags)
			errnoIs(t, name, tc.grow(f), unix.EFBIG)
			r, _ := a.Getattr(t.Context(), &guestpb.HomeNodeRequest{Path: f.p, Handle: f.h})
			if size := r.GetAttr().GetSize(); size > maxStaged {
				t.Errorf("the stage holds %d bytes, past %d", size, maxStaged)
			}
			expectWhole(t, name, home, rel, b, old)
			f.release()
			host := readHost(t, filepath.Join(home, rel))
			if full := old + strings.Repeat("\x00", maxStaged-len(old)); host != old && host != full {
				t.Errorf("after the close the host reads %d bytes %.40q..., want the old file or it filled to the limit", len(host), host)
			}
		})
	}
}

// A pinned file that grows well past a login file's size is still saved
// whole, and one already past the limit is written in place, as the guest
// sends open(O_TRUNC): an open, then a size set by path.
func TestAGrowingPinnedFileIsStillSaved(t *testing.T) {
	rel := pinnedNames[1]
	size := uint64(0)
	for name, tc := range map[string]struct {
		from    int64
		inPlace bool
	}{"a file of 1 MiB rewritten at 3 MiB": {1 << 20, false}, "a file past the limit": {maxStaged + 1, true}} {
		t.Run(name, func(t *testing.T) {
			home := pinnedHome(t)
			host := filepath.Join(home, rel)
			if err := os.Truncate(host, tc.from); err != nil {
				t.Fatal(err)
			}
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			before := inode(t, host)
			f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
			r, _ := a.Setattr(t.Context(), &guestpb.HomeSetattrRequest{Path: f.p, Size: &size})
			f.must("the truncate by path", r.GetErrno())
			var next string
			for i := range 3 {
				chunk := strings.Repeat(string(rune('a'+i)), maxIO)
				f.write(int64(i*maxIO), chunk)
				next += chunk
			}
			f.release()
			if got := readHost(t, host); got != next {
				t.Errorf("the host reads %d bytes, want the %d written", len(got), len(next))
			}
			if got := readVia(t, b, pinnedShare(rel)); got != next[:maxIO] {
				t.Errorf("another VM reads %.20q..., want the new file", got)
			}
			if (inode(t, host) == before) != tc.inPlace {
				t.Errorf("the file kept its inode: %v, want %v", inode(t, host) == before, tc.inPlace)
			}
		})
	}
}

// A publication below the reserve is refused before its copy: Fsync answers
// ENOSPC, Release EIO, the file stays as it was, and a later Fsync with
// space again publishes.
func TestAPublicationBelowTheReserveLeavesTheFile(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[1]
	old, next, last := madeUp(rel, "old", 300), madeUp(rel, "new", 200), madeUp(rel, "last", 100)
	a, b := newMeasuredVM(t, home), pinnedVM(t, home)
	f := openPinned(t, a.server, pinnedShare(rel), unix.O_WRONLY)
	f.truncate(0)
	f.write(0, next)
	a.free.Store(1 << 30)
	a.next(nil)
	r, _ := a.Fsync(t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
	errnoIs(t, "an fsync below the reserve", r.GetErrno(), unix.ENOSPC)
	expectWhole(t, "an fsync below the reserve", home, rel, b, old)
	expectNoLeftovers(t, filepath.Join(home, filepath.Dir(rel)))
	a.free.Store(50 << 30)
	a.next(nil)
	f.fsync()
	expectWhole(t, "an fsync with space again", home, rel, b, next)
	f.truncate(0)
	f.write(0, last)
	a.free.Store(1 << 30)
	a.next(nil)
	r, _ = a.Release(t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
	errnoIs(t, "a close below the reserve", r.GetErrno(), unix.EIO)
	expectWhole(t, "a close below the reserve", home, rel, b, next)
	expectNoLeftovers(t, filepath.Join(home, filepath.Dir(rel)))
}

// A program saving the file twice in a row: the first close's Release
// reaches the service after the second open, which truncates the shared
// stage while that Release publishes. The publication is of the first save
// whole, and the second save's own close then publishes it, or nothing if
// it wrote nothing. The guest sends open(O_TRUNC) as an open and a size
// set by path; the service also takes O_TRUNC at the open.
func TestASecondSaveNeverEmptiesTheFirstSavesPublication(t *testing.T) {
	rel := pinnedNames[0]
	first, second := madeUp(rel, "first", 200), madeUp(rel, "second", 250)
	for name, writes := range map[string]bool{"the second save writes": true, "the second save writes nothing": false} {
		for _, byPath := range []bool{true, false} {
			run := name
			if byPath {
				run += ", truncated by path"
			}
			t.Run(run, func(t *testing.T) {
				home := pinnedHome(t)
				a, b := pinnedVM(t, home), pinnedVM(t, home)
				p := pinnedShare(rel)
				flags, size := unix.O_WRONLY|unix.O_TRUNC, uint64(0)
				if byPath {
					flags = unix.O_WRONLY
				}
				truncate := func() int32 {
					if !byPath {
						return 0
					}
					r, _ := a.Setattr(t.Context(), &guestpb.HomeSetattrRequest{Path: p, Size: &size})
					return r.GetErrno()
				}
				one := openPinned(t, a, p, flags)
				one.must("the first truncate", truncate())
				one.write(0, first)
				handleIDs++
				two := &pinnedFile{t: t, s: a, p: p, h: handle(handleIDs, flags)}
				var opened *guestpb.HomeEntryReply
				var truncated int32
				var done <-chan struct{}
				a.publishing = func() {
					a.publishing = nil
					done = meanwhile(func() {
						if opened, _ = a.Open(t.Context(), &guestpb.HomeOpenRequest{Path: p, Handle: two.h}); opened.GetErrno() == 0 {
							truncated = truncate()
						}
					})
				}
				one.release()
				<-done
				two.must("the second open", opened.GetErrno())
				two.must("the second truncate", truncated)
				two.h.Node = opened.GetAttr().GetNode()
				expectWhole(t, "the first save's late close", home, rel, b, first)
				if writes {
					two.write(0, second)
					two.release()
					expectWhole(t, "the second save's close", home, rel, b, second)
					return
				}
				two.release()
				expectWhole(t, "the second save's close", home, rel, b, first)
			})
		}
	}
}

// A size set by path while the VM's writer holds the stage goes to the
// stage, also when the writer closes while it is applied; it never
// publishes the writer's stage itself, so a writer's truncate is not
// published by it.
func TestASizeSetByPathNeverPublishesAWritersStage(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[2]
	old := madeUp(rel, "old", 300)
	a, b := newMeasuredVM(t, home), pinnedVM(t, home)
	w := openPinned(t, a.server, pinnedShare(rel), unix.O_WRONLY)
	w.truncate(0)
	var released *guestpb.HomeErrnoReply
	var done <-chan struct{}
	a.next(func() {
		done = meanwhile(func() {
			released, _ = a.Release(t.Context(), &guestpb.HomeHandleRequest{Path: w.p, Handle: w.h})
		})
	})
	size := uint64(0)
	r, _ := a.Setattr(t.Context(), &guestpb.HomeSetattrRequest{Path: w.p, Size: &size})
	w.must("a size set by path", r.GetErrno())
	<-done
	w.must("the writer's close", released.GetErrno())
	expectWhole(t, "a size set by path as the writer closed", home, rel, b, old)
}

// A mode set by path before a writer's close goes with its publication; one
// set while the close publishes, or after it, reaches the published file
// in place, and one set while a close below the reserve publishes nothing
// reaches the file as it was, without publishing the writer's version.
func TestAModeSetByPathAroundAWritersClose(t *testing.T) {
	rel := pinnedNames[3]
	old, next := madeUp(rel, "old", 300), madeUp(rel, "new", 120)
	for _, order := range []string{"before", "during", "during a refused", "after"} {
		t.Run(order, func(t *testing.T) {
			home := pinnedHome(t)
			host := filepath.Join(home, rel)
			a, b := newMeasuredVM(t, home), pinnedVM(t, home)
			w := openPinned(t, a.server, pinnedShare(rel), unix.O_WRONLY)
			w.truncate(0)
			w.write(0, next)
			mode := uint32(0o604)
			chmod := func() int32 {
				r, _ := a.Setattr(t.Context(), &guestpb.HomeSetattrRequest{Path: w.p, Mode: &mode})
				return r.GetErrno()
			}
			var errno int32
			want := next
			switch order {
			case "before":
				errno = chmod()
				w.release()
			case "during", "during a refused":
				var done <-chan struct{}
				a.publishing = func() {
					a.publishing = nil
					if order == "during a refused" {
						a.free.Store(1 << 30)
						a.next(nil)
					}
					done = meanwhile(func() { errno = chmod() })
				}
				r, _ := a.Release(t.Context(), &guestpb.HomeHandleRequest{Path: w.p, Handle: w.h})
				<-done
				if order == "during a refused" {
					errnoIs(t, "a close below the reserve", r.GetErrno(), unix.EIO)
					want = old
				} else {
					w.must("release", r.GetErrno())
				}
			case "after":
				w.release()
				published := inode(t, host)
				errno = chmod()
				if inode(t, host) != published {
					t.Errorf("a mode set by path after the close replaced the file")
				}
			}
			w.must("chmod "+order+" the close", errno)
			expectWhole(t, "the close", home, rel, b, want)
			var st unix.Stat_t
			if err := unix.Lstat(host, &st); err != nil || st.Mode&0o7777 != mode {
				t.Errorf("the file's mode is %o, %v; want %o", st.Mode&0o7777, err, mode)
			}
		})
	}
}
