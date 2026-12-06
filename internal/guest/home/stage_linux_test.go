package home

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/3xDevOps/cloudfield/internal/guest/guestpb"
)

// pinnedNames are the login files a session pins, each served as its own
// pinned share after share 0, the whole home.
var pinnedNames = []string{".claude/.credentials.json", ".claude/.claude.json", ".claude/.config.json", ".gemini/oauth_creds.json"}

// pinnedHome is a home holding a made-up version of each pinned file.
func pinnedHome(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	for _, rel := range pinnedNames {
		if err := os.MkdirAll(filepath.Join(home, filepath.Dir(rel)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, rel), []byte(madeUp(rel, "old", 300)), 0o640); err != nil {
			t.Fatal(err)
		}
	}
	return home
}

// madeUp is a made-up whole file: tag and padding to size.
func madeUp(rel, tag string, size int) string {
	head := `{"file":"` + rel + `","version":"` + tag + `","pad":"`
	return head + strings.Repeat(tag[:1], max(size-len(head)-2, 0)) + `"}`
}

// pinnedVM is one VM's service over home: share 0 the home, then each
// pinned file, then the same files read-only, then the first as a plain
// subpath.
func pinnedVM(t *testing.T, home string) *server {
	t.Helper()
	s := newServer(pinnedConfig(home), Reserve{MinFree: -1})
	t.Cleanup(s.close)
	return s
}

func pinnedConfig(home string) Config {
	shares := []Share{{Source: home}}
	for _, rel := range pinnedNames {
		shares = append(shares, Share{Source: home, Subpath: rel, Pinned: true})
	}
	for _, rel := range pinnedNames {
		shares = append(shares, Share{Source: home, Subpath: rel, Pinned: true, ReadOnly: true})
	}
	shares = append(shares, Share{Source: home, Subpath: pinnedNames[0]})
	return Config{UID: uint32(os.Getuid()), GID: uint32(os.Getgid()), Shares: shares}
}

// pinnedShare is the service path of rel's pinned share.
func pinnedShare(rel string) string { return strconv.Itoa(1 + slices.Index(pinnedNames, rel)) }

type pinnedFile struct {
	t *testing.T
	s *server
	p string
	h *guestpb.HomeHandle
}

var handleIDs uint64

func openPinned(t *testing.T, s *server, p string, flags int) *pinnedFile {
	t.Helper()
	handleIDs++
	h := handle(handleIDs, flags)
	r, _ := s.Open(t.Context(), &guestpb.HomeOpenRequest{Path: p, Handle: h})
	if r.GetErrno() != 0 {
		t.Fatalf("open %s = %v", p, syscall.Errno(r.GetErrno()))
	}
	h.Node = r.GetAttr().GetNode()
	return &pinnedFile{t: t, s: s, p: p, h: h}
}

func (f *pinnedFile) must(what string, errno int32) {
	f.t.Helper()
	if errno != 0 {
		f.t.Fatalf("%s %s = %v", what, f.p, syscall.Errno(errno))
	}
}

func (f *pinnedFile) truncate(size uint64) {
	f.t.Helper()
	r, _ := f.s.Setattr(f.t.Context(), &guestpb.HomeSetattrRequest{Path: f.p, Handle: f.h, Size: &size})
	f.must("truncate", r.GetErrno())
}

func (f *pinnedFile) write(off int64, data string) {
	f.t.Helper()
	r, _ := f.s.Write(f.t.Context(), &guestpb.HomeWriteRequest{Path: f.p, Handle: f.h, Offset: off, Data: []byte(data)})
	f.must("write", r.GetErrno())
}

// chmod is an fchmod as the kernel sends it: by path, without the handle.
func (f *pinnedFile) chmod(mode uint32) {
	f.t.Helper()
	r, _ := f.s.Setattr(f.t.Context(), &guestpb.HomeSetattrRequest{Path: f.p, Mode: &mode})
	f.must("chmod", r.GetErrno())
}

func (f *pinnedFile) fsync() {
	f.t.Helper()
	r, _ := f.s.Fsync(f.t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
	f.must("fsync", r.GetErrno())
}

func (f *pinnedFile) release() {
	f.t.Helper()
	r, _ := f.s.Release(f.t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
	f.must("release", r.GetErrno())
}

func (f *pinnedFile) readAll() string {
	f.t.Helper()
	r, _ := f.s.Read(f.t.Context(), &guestpb.HomeReadRequest{Path: f.p, Handle: f.h, Size: maxIO})
	f.must("read", r.GetErrno())
	return string(r.GetData())
}

// readVia reads p through a new handle of s, as another VM opens the file.
func readVia(t *testing.T, s *server, p string) string {
	t.Helper()
	f := openPinned(t, s, p, unix.O_RDONLY)
	defer f.release()
	return f.readAll()
}

// expectWhole checks that VM b and the host both read want.
func expectWhole(t *testing.T, step, home, rel string, b *server, want ...string) {
	t.Helper()
	host, err := os.ReadFile(filepath.Join(home, rel))
	if err != nil {
		t.Fatal(err)
	}
	for who, got := range map[string]string{"the host": string(host), "another VM": readVia(t, b, pinnedShare(rel))} {
		if !slices.Contains(want, got) {
			t.Fatalf("after %s %s reads %d bytes %.40q..., want a whole one of %d versions", step, who, len(got), got, len(want))
		}
	}
}

func inode(t *testing.T, p string) uint64 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		t.Fatal(err)
	}
	return st.Ino
}

// expectNoLeftovers checks that dir holds only names that are not a
// service's staged versions.
func expectNoLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), publishPrefix) {
			t.Errorf("%s holds the staged version %s", dir, e.Name())
		}
	}
}

func TestAPinnedFileRewrittenInPlaceIsPublishedWhole(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			old, next := madeUp(rel, "old", 300), madeUp(rel, "new", 120)
			f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
			expectWhole(t, "the open", home, rel, b, old)
			f.truncate(0)
			expectWhole(t, "the truncate", home, rel, b, old)
			f.write(0, next)
			expectWhole(t, "the write", home, rel, b, old)
			f.chmod(0o600)
			expectWhole(t, "the fchmod", home, rel, b, old)
			f.fsync()
			expectWhole(t, "the fsync", home, rel, b, next)
			f.release()
			expectWhole(t, "the close", home, rel, b, next)
			expectNoLeftovers(t, filepath.Join(home, filepath.Dir(rel)))
		})
	}
}

func TestAPinnedFileOpenedWithTruncationIsPublishedWholeAtClose(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			old, next := madeUp(rel, "old", 300), madeUp(rel, "new", 500)
			f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY|unix.O_TRUNC)
			expectWhole(t, "the open", home, rel, b, old)
			f.write(0, next)
			expectWhole(t, "the write", home, rel, b, old)
			f.release()
			expectWhole(t, "the close", home, rel, b, next)
		})
	}
}

// A writer stopped after its truncate, by its service ending or by its
// close, publishes nothing, and no staged version is left behind.
func TestAPinnedFileWriterStoppedAfterItsTruncateLeavesTheOldFile(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			b := pinnedVM(t, home)
			old := madeUp(rel, "old", 300)
			a := newServer(pinnedConfig(home), Reserve{MinFree: -1})
			openPinned(t, a, pinnedShare(rel), unix.O_WRONLY).truncate(0)
			a.close()
			expectWhole(t, "the service ended", home, rel, b, old)
			killed := openPinned(t, b, pinnedShare(rel), unix.O_WRONLY|unix.O_TRUNC)
			killed.release()
			expectWhole(t, "a writer closed between its truncate and its write", home, rel, b, old)
			expectNoLeftovers(t, filepath.Join(home, filepath.Dir(rel)))
		})
	}
}

// A service that died between the link and the rename left a staged
// version; the next service on the home removes it, unless a live one holds
// it, and never follows a symlink named so. A file of that name the
// service did not mark, or with a second link, is left too.
func TestAServiceRemovesTheStagedVersionsDeadServicesLeft(t *testing.T) {
	home := pinnedHome(t)
	dir := filepath.Join(home, ".claude")
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	dead, live, link := publishPrefix+rand.Text(), publishPrefix+rand.Text(), publishPrefix+rand.Text()
	unmarked, linked := publishPrefix+rand.Text(), publishPrefix+rand.Text()
	for _, name := range []string{dead, live, ".cloudfield-publish-mine", unmarked, linked} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if name != unmarked {
			if err := unix.Setxattr(filepath.Join(dir, name), stagedMark, nil, 0); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := os.Link(filepath.Join(dir, linked), filepath.Join(home, "kept")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, link)); err != nil {
		t.Fatal(err)
	}
	held, err := os.OpenFile(filepath.Join(dir, live), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err = unix.FcntlFlock(held.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_WRLCK}); err != nil {
		t.Fatal(err)
	}
	pinnedVM(t, home)
	for name, want := range map[string]bool{dead: false, live: true, link: true, ".cloudfield-publish-mine": true, unmarked: true, linked: true} {
		if _, err := os.Lstat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s is there: %v, want %v", name, err == nil, want)
		}
	}
	if data, _ := os.ReadFile(outside); string(data) != "outside" {
		t.Errorf("the file the symlink names reads %q", data)
	}
}

// Two VMs writing at once each publish a whole version; whatever the order
// of their steps, the file is one of them, the last published.
func TestTwoVMsWritingAPinnedFileNeverMixIt(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			old := madeUp(rel, "old", 300)
			versions := []string{madeUp(rel, "a-version", 200), madeUp(rel, "b-version", 260)}
			for _, order := range interleavings(5, 5) {
				home := pinnedHome(t)
				vms := []*server{pinnedVM(t, home), pinnedVM(t, home)}
				reader := pinnedVM(t, home)
				files := make([]*pinnedFile, 2)
				step := []int{0, 0}
				published := old
				for _, w := range order {
					switch step[w] {
					case 0:
						files[w] = openPinned(t, vms[w], pinnedShare(rel), unix.O_RDWR)
					case 1:
						files[w].truncate(0)
					case 2:
						files[w].write(0, versions[w])
					case 3:
						files[w].fsync()
						published = versions[w]
					case 4:
						files[w].release()
					}
					step[w]++
					expectWhole(t, "step "+strconv.Itoa(step[w])+" of writer "+strconv.Itoa(w), home, rel, reader, old, versions[0], versions[1])
				}
				expectWhole(t, "both closed", home, rel, reader, published)
			}
		})
	}
}

// interleavings lists every order of a steps of writer 0 and b of writer 1.
func interleavings(a, b int) [][]int {
	if a == 0 || b == 0 {
		order := slices.Repeat([]int{0}, a)
		return [][]int{append(order, slices.Repeat([]int{1}, b)...)}
	}
	var out [][]int
	for _, rest := range interleavings(a-1, b) {
		out = append(out, append([]int{0}, rest...))
	}
	for _, rest := range interleavings(a, b-1) {
		out = append(out, append([]int{1}, rest...))
	}
	return out
}

// A reader in the writing VM reads the staged version at once, by a new
// handle and by path; another VM reads the old one until the publication.
func TestTheWritingVMReadsItsStagedVersion(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			old, next := madeUp(rel, "old", 300), madeUp(rel, "new", 120)
			f := openPinned(t, a, pinnedShare(rel), unix.O_RDWR)
			f.truncate(0)
			f.write(0, next)
			if got := f.readAll(); got != next {
				t.Errorf("the writing handle reads %.40q, want the staged version", got)
			}
			if got := readVia(t, a, pinnedShare(rel)); got != next {
				t.Errorf("another handle in the writing VM reads %.40q, want the staged version", got)
			}
			r, _ := a.Getattr(t.Context(), &guestpb.HomeNodeRequest{Path: pinnedShare(rel)})
			if r.GetAttr().GetSize() != uint64(len(next)) {
				t.Errorf("the writing VM's getattr by path has size %d, want %d", r.GetAttr().GetSize(), len(next))
			}
			expectWhole(t, "the write", home, rel, b, old)
			f.release()
			expectWhole(t, "the close", home, rel, b, next)
		})
	}
}

func TestAWriteAfterAnFsyncIsPublishedAgain(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			a, b := pinnedVM(t, home), pinnedVM(t, home)
			host := filepath.Join(home, rel)
			first, second := madeUp(rel, "first", 200), madeUp(rel, "second", 150)
			f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
			f.truncate(0)
			f.write(0, first)
			before := inode(t, host)
			f.fsync()
			expectWhole(t, "the first fsync", home, rel, b, first)
			published := inode(t, host)
			f.truncate(0)
			f.write(0, second)
			expectWhole(t, "the second write", home, rel, b, first)
			f.fsync()
			expectWhole(t, "the second fsync", home, rel, b, second)
			f.release()
			expectWhole(t, "the close", home, rel, b, second)
			if again := inode(t, host); before == published || published == again {
				t.Errorf("inodes %d, %d, %d: want each fsync to publish a new file", before, published, again)
			}
		})
	}
}

func TestAPinnedFileOpenedForWritingButNotWrittenStaysTheSameFile(t *testing.T) {
	for _, rel := range pinnedNames {
		t.Run(rel, func(t *testing.T) {
			home := pinnedHome(t)
			a := pinnedVM(t, home)
			before := inode(t, filepath.Join(home, rel))
			f := openPinned(t, a, pinnedShare(rel), unix.O_RDWR)
			f.fsync()
			f.release()
			if after := inode(t, filepath.Join(home, rel)); after != before {
				t.Errorf("the file went from inode %d to %d without a write", before, after)
			}
		})
	}
}

// A repeated Fsync or Release is answered from its first run and publishes
// nothing more; a late first attempt of an Fsync the guest gave up on runs
// nowhere.
func TestARepeatedPublicationPublishesOnce(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	host := filepath.Join(home, rel)
	c := &keptCall{t: t, s: pinnedVM(t, home), k: newKept()}
	c.heard = c.k.service
	const boot = "00000000000000c1"
	h := handle(1, unix.O_RDWR)
	p := pinnedShare(rel)
	size := uint64(0)
	for n, req := range []any{
		&guestpb.HomeOpenRequest{Path: p, Handle: h},
		&guestpb.HomeSetattrRequest{Path: p, Handle: h, Size: &size},
		&guestpb.HomeWriteRequest{Path: p, Handle: h, Data: []byte(madeUp(rel, "new", 100))},
	} {
		if errno := c.errno(boot, uint64(n+1), uint64(n+1), 1, req); errno != 0 {
			t.Fatalf("%T = %v", req, errno)
		}
	}
	sync := fsync{&guestpb.HomeHandleRequest{Path: p, Handle: h}}
	if errno := c.errno(boot, 4, 4, 2, sync); errno != 0 {
		t.Fatalf("fsync repeat = %v", errno)
	}
	published, runs := inode(t, host), c.runs
	if errno := c.errno(boot, 4, 4, 1, sync); errno != 0 || c.runs != runs {
		t.Errorf("the late first attempt of the fsync = %v, ran %v; want its repeat's answer and no run", errno, c.runs != runs)
	}
	if errno := c.errno(boot, 5, 5, 1, &guestpb.HomeWriteRequest{Path: p, Handle: h, Data: []byte("x")}); errno != 0 {
		t.Fatal(errno)
	}
	if _, err := c.do(boot, 4, 6, 1, sync); !lost(err) {
		t.Errorf("a first attempt below done-below = %v, want its result lost", err)
	}
	if inode(t, host) != published {
		t.Errorf("a repeated or refused fsync published again")
	}
	release := &guestpb.HomeHandleRequest{Path: p, Handle: h}
	for attempt := 1; attempt <= 2; attempt++ {
		if errno := c.errno(boot, 6, 6, attempt, release); errno != 0 {
			t.Fatalf("release attempt %d = %v", attempt, errno)
		}
		if attempt == 1 {
			published = inode(t, host)
		}
	}
	if inode(t, host) != published {
		t.Errorf("a repeated release published again")
	}
	if data, _ := os.ReadFile(host); string(data) != "x"+madeUp(rel, "new", 100)[1:] {
		t.Errorf("the file reads %.40q", data)
	}
}

func TestAPinnedFilePublishesOnlyBeneathItsShare(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[0]
	host := filepath.Join(home, rel)
	a := pinnedVM(t, home)
	outside := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(outside, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Run("a symlink in place of the file at the publication", func(t *testing.T) {
		f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY)
		f.truncate(0)
		f.write(0, "new")
		if err := os.Remove(host); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, host); err != nil {
			t.Fatal(err)
		}
		r, _ := a.Fsync(t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
		if syscall.Errno(r.GetErrno()) != unix.ESTALE {
			t.Errorf("fsync over a symlink = %v, want ESTALE", syscall.Errno(r.GetErrno()))
		}
		r, _ = a.Release(t.Context(), &guestpb.HomeHandleRequest{Path: f.p, Handle: f.h})
		if syscall.Errno(r.GetErrno()) != unix.EIO {
			t.Errorf("release over a symlink = %v, want EIO", syscall.Errno(r.GetErrno()))
		}
		if target, err := os.Readlink(host); err != nil || target != outside {
			t.Errorf("the symlink is now %q, %v", target, err)
		}
		if data, _ := os.ReadFile(outside); string(data) != "outside" {
			t.Errorf("the file the symlink names reads %q", data)
		}
		expectNoLeftovers(t, filepath.Dir(host))
		if err := os.Remove(host); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(host, []byte("plain"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("a read-only share", func(t *testing.T) {
		r, _ := a.Open(t.Context(), &guestpb.HomeOpenRequest{Path: strconv.Itoa(1 + len(pinnedNames)), Handle: handle(99, unix.O_WRONLY)})
		if syscall.Errno(r.GetErrno()) != unix.EROFS {
			t.Errorf("a write open of a read-only pinned share = %v, want EROFS", syscall.Errno(r.GetErrno()))
		}
	})
	for name, p := range map[string]string{"the home share": "0/" + rel, "a plain subpath share": strconv.Itoa(1 + 2*len(pinnedNames))} {
		t.Run(name, func(t *testing.T) {
			before := inode(t, host)
			f := openPinned(t, a, p, unix.O_WRONLY)
			f.truncate(0)
			f.write(0, "in place")
			f.fsync()
			f.release()
			if data, _ := os.ReadFile(host); inode(t, host) != before || string(data) != "in place" {
				t.Errorf("the file reads %q at inode %d, want it written in place at %d", data, inode(t, host), before)
			}
		})
	}
}

func TestAPublishedFileKeepsItsOwnerAndMode(t *testing.T) {
	home := pinnedHome(t)
	rel := pinnedNames[1]
	host := filepath.Join(home, rel)
	a := pinnedVM(t, home)
	var before unix.Stat_t
	if err := unix.Lstat(host, &before); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []uint32{0, 0o600} {
		f := openPinned(t, a, pinnedShare(rel), unix.O_WRONLY|unix.O_TRUNC)
		f.write(0, "v")
		want := before.Mode & 0o7777
		if mode != 0 {
			f.chmod(mode)
			want = mode
		}
		f.release()
		var after unix.Stat_t
		if err := unix.Lstat(host, &after); err != nil {
			t.Fatal(err)
		}
		if after.Mode&0o7777 != want || after.Uid != before.Uid || after.Gid != before.Gid || after.Ino == before.Ino {
			t.Errorf("published with mode %o, owner %d:%d, inode %d; want %o, %d:%d, a new inode", after.Mode&0o7777, after.Uid, after.Gid, after.Ino, want, before.Uid, before.Gid)
		}
		if _, err := unix.Getxattr(host, stagedMark, nil); !errors.Is(err, unix.ENODATA) {
			t.Errorf("the published file's %s: %v, want none", stagedMark, err)
		}
	}
}
