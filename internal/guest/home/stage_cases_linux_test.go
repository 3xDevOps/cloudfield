package home

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/disk"
	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

func listing(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// Only an Fsync publishes an empty file: a close after a truncate alone is
// what a writer killed before its write leaves.
func TestAnEmptyPinnedFileIsPublishedOnlyByAnFsync(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			old := madeUp(rel, "old", 300)
			f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
			f.truncate(0)
			f.release()
			expectWhole(t, "a truncate and a close", home, rel, b, old)
			f = openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
			f.truncate(0)
			f.fsync()
			expectWhole(t, "a truncate and an fsync", home, rel, b, "")
			f.release()
		})
	}
}

// A size set without an open for truncation, and an overwrite of part of
// the file, start from its content and reach the host only when published.
func TestAPinnedFileChangedWithoutATruncatingOpenStartsFromItsContent(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			old := madeUp(rel, "old", 300)
			f := openPinned(t, a, pinnedShare(rel), unix.O_RDWR)
			f.write(5, "XYZ")
			expectWhole(t, "a partial overwrite", home, rel, b, old)
			f.truncate(100)
			expectWhole(t, "a size set on the handle", home, rel, b, old)
			size := uint64(50)
			r, _ := a.Setattr(t.Context(), &guestpb.HomeSetattrRequest{Path: pinnedShare(rel), Size: &size})
			f.must("a size set by path", r.GetErrno())
			expectWhole(t, "a size set by path while staged", home, rel, b, old)
			f.fsync()
			expectWhole(t, "the fsync", home, rel, b, old[:5]+"XYZ"+old[8:50])
			f.release()
			size = 20
			before := inode(t, filepath.Join(home, rel))
			r, _ = a.Setattr(t.Context(), &guestpb.HomeSetattrRequest{Path: pinnedShare(rel), Size: &size})
			f.must("a size set by path with no handle open", r.GetErrno())
			expectWhole(t, "a size set by path with no handle open", home, rel, b, old[:5]+"XYZ"+old[8:20])
			if inode(t, filepath.Join(home, rel)) == before {
				t.Errorf("a size set by path with no handle open cut the file in place")
			}
		})
	}
}

// No guest names a staged version through any share: it is refused by name
// and left out of listings, and the stage itself has no name.
func TestAGuestCannotNameAStagedVersion(t *testing.T) {
	home := pinnedHome(t)
	dir := filepath.Join(home, ".claude")
	a := pinnedVM(t, home)
	planted := publishPrefix + "AAAAAAAAAAAAAAAAAAAAAAAAAA"
	if err := os.WriteFile(filepath.Join(dir, planted), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := "0/.claude/" + planted
	for name, errno := range map[string]int32{
		"lookup": func() int32 { r, _ := a.Lookup(t.Context(), &guestpb.HomeNodeRequest{Path: p}); return r.GetErrno() }(),
		"open": func() int32 {
			r, _ := a.Open(t.Context(), &guestpb.HomeOpenRequest{Path: p, Handle: handle(90, unix.O_RDONLY)})
			return r.GetErrno()
		}(),
		"create": func() int32 {
			r, _ := a.Open(t.Context(), &guestpb.HomeOpenRequest{Path: "0/.claude/" + publishPrefix + "x", Handle: handle(91, unix.O_RDWR), Create: true})
			return r.GetErrno()
		}(),
		"rename to": func() int32 {
			r, _ := a.Rename(t.Context(), &guestpb.HomeRenameRequest{Path: "0/.claude/.claude.json", NewPath: p})
			return r.GetErrno()
		}(),
	} {
		if syscall.Errno(errno) != unix.ENOENT {
			t.Errorf("%s of a staged version's name = %v, want ENOENT", name, syscall.Errno(errno))
		}
	}
	r, _ := a.Readdir(t.Context(), &guestpb.HomeNodeRequest{Path: "0/.claude"})
	for _, e := range r.GetEntries() {
		if e.GetName() == planted {
			t.Errorf("the listing shows %s", planted)
		}
	}
	before := listing(t, dir)
	f := openPinned(t, a, pinnedShare(pinnedNames[0]), unix.O_WRONLY)
	f.truncate(0)
	f.write(0, "staged")
	if during := listing(t, dir); !slices.Equal(before, during) {
		t.Errorf("staging changed the directory from %q to %q", before, during)
	}
	f.release()
}

// A handle that never closes, as in a frozen VM, publishes nothing, and its
// stage goes with the service.
func TestAPinnedFileHandleThatNeverClosesPublishesNothing(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[3]
	dir := filepath.Join(home, filepath.Dir(rel))
	old := madeUp(rel, "old", 300)
	b := pinnedVM(t, home)
	a := newServer(pinnedConfig(home), Reserve{MinFree: -1})
	before := listing(t, dir)
	f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	f.truncate(0)
	f.write(0, "never closed")
	for range 3 {
		expectWhole(t, "a write never closed", home, rel, b, old)
	}
	a.close()
	expectWhole(t, "the service ended", home, rel, b, old)
	if after := listing(t, dir); !slices.Equal(before, after) {
		t.Errorf("the directory went from %q to %q", before, after)
	}
}

// Two handles of one VM share its stage: each publication holds both
// writes, and a handle opened before the first write keeps the file it
// opened.
func TestTwoHandlesOfOneVMShareTheStage(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	old := madeUp(rel, "old", 300)
	a, b := pinnedVM(t, home), pinnedVM(t, home)
	early := openPinned(t, a, pinnedShare(rel), unix.O_RDONLY)
	one := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	two := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	one.truncate(0)
	two.write(0, "both")
	late := openPinned(t, a, pinnedShare(rel), unix.O_RDONLY)
	if got := late.readAll(); got != "both" {
		t.Errorf("a reader opened after the write reads %q", got)
	}
	if got := early.readAll(); got != old {
		t.Errorf("a reader opened before the write reads %.40q, want the file it opened", got)
	}
	one.fsync()
	expectWhole(t, "the first fsync", home, rel, b, "both")
	two.write(4, "!")
	one.release()
	expectWhole(t, "the first close", home, rel, b, "both!")
	two.release()
	early.release()
	late.release()
}

// The pinned name removed or replaced on the host while a stage exists: a
// publication never brings a removed file back, and replaces another file.
func TestAPinnedNameRemovedOrReplacedWhileStaged(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	host := filepath.Join(home, rel)
	a := pinnedVM(t, home)
	r, _ := a.Rename(t.Context(), &guestpb.HomeRenameRequest{Path: pinnedShare(rel), NewPath: pinnedShare(rel) + "x"})
	if syscall.Errno(r.GetErrno()) == 0 {
		t.Errorf("a rename of the pinned share's root succeeded")
	}
	f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	f.write(0, "staged")
	if err := os.Remove(host); err != nil {
		t.Fatal(err)
	}
	s, _ := a.Fsync(t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
	if syscall.Errno(s.GetErrno()) != unix.ESTALE {
		t.Errorf("fsync with the name removed = %v, want ESTALE", syscall.Errno(s.GetErrno()))
	}
	if _, err := os.Lstat(host); err == nil {
		t.Errorf("the removed file came back")
	}
	if err := os.WriteFile(host, []byte("another"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.fsync()
	if data, _ := os.ReadFile(host); string(data)[:6] != "staged" {
		t.Errorf("the file reads %.40q, want the staged version over the other file", data)
	}
	f.release()
	expectNoLeftovers(t, filepath.Dir(host))
}

// Another writer of the VM closing while a change is on its way into the
// stage publishes the stage without it, and the change's own Fsync still
// publishes it. The reserve's reading is the one point inside a change
// where a test can run something: a truncate's.
func TestAChangeLandingDuringAPublicationIsPublishedAfter(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	old := madeUp(rel, "old", 300)
	b := pinnedVM(t, home)
	a := newServer(pinnedConfig(home), Reserve{Dir: "/data", MinFree: 0})
	t.Cleanup(a.close)
	var during func()
	a.space.measure = func(string) (disk.Usage, error) {
		if during != nil {
			during()
			during = nil
		}
		return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 50 << 30}, nil
	}
	w := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	other := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	// The next truncate reads the reserve before it cuts.
	a.space.read = time.Time{}
	during = other.release
	w.truncate(100)
	w.fsync()
	expectWhole(t, "the fsync", home, rel, b, old[:100])
	w.release()
}

// A reader sharing the stage keeps reading it after the last writer
// closes, but the stage no longer stands for the file: a mode set by path
// then reaches the file, and the reader's Fsync publishes nothing, before
// the writer closes or after.
func TestAStageHeldOnlyByAReaderIsNotTheFile(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[1]
	host := filepath.Join(home, rel)
	old, next := madeUp(rel, "old", 300), madeUp(rel, "new", 120)
	a, b := pinnedVM(t, home), pinnedVM(t, home)

	w := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	w.truncate(0)
	r := openPinned(t, a, pinnedShare(rel), unix.O_RDONLY)
	r.fsync()
	expectWhole(t, "a reader's fsync of the writer's truncate", home, rel, b, old)
	w.release()
	r.fsync()
	expectWhole(t, "a reader's fsync after the writer closed", home, rel, b, old)
	if got := readVia(t, a, pinnedShare(rel)); got != old {
		t.Errorf("a reader opened after the writer closed reads %.40q, want the file", got)
	}
	w = openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	w.write(0, "X")
	w.fsync()
	expectWhole(t, "a later writer's partial overwrite", home, rel, b, "X"+old[1:])
	w.release()
	r.release()

	w = openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
	w.truncate(0)
	w.write(0, next)
	r = openPinned(t, a, pinnedShare(rel), unix.O_RDONLY)
	w.fsync()
	w.release()
	r.chmod(0o604)
	if got := r.readAll(); got != next {
		t.Errorf("the reader reads %.40q, want the version it opened", got)
	}
	r.release()
	expectWhole(t, "the reader closed", home, rel, b, next)
	if info, err := os.Stat(host); err != nil || info.Mode().Perm() != 0o604 {
		t.Errorf("the file's mode after a chmod answered as done: %v, %v; want 604", info.Mode().Perm(), err)
	}
}
