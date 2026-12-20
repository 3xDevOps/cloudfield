package helper

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The measured image of CLO-566: 4 GiB of 4 KiB blocks made with mkfs's
// defaults, statfs right after the mount.
const (
	imageBlocks   = 1048576
	imageFBlocks  = 1011640
	imageFree     = 1011634
	imageRootResv = 52428
	imageReserve  = 4096
)

func imageStatfs(free, rootReserved, reserve int64) unix.Statfs_t {
	return unix.Statfs_t{Bsize: 4096, Blocks: imageFBlocks, Bfree: uint64(free), Bavail: uint64(max(free-rootReserved-reserve, 0))}
}

func TestReservesLeaveWhatIsLeftOfTheLimit(t *testing.T) {
	t.Parallel()
	const gib, mib = int64(1 << 30), int64(1 << 20)
	disk := func(rootReserved int64, checkout bool) budgetDisk {
		return budgetDisk{checkout: checkout, firstSeen: imageReserve, rootReserved: rootReserved, then: imageStatfs(imageFree, rootReserved, imageReserve)}
	}
	for _, c := range []struct {
		name         string
		limit, used  int64
		rootReserved int64
		agentRoot    bool
		checkout     bool
		want         int64
	}{
		// The values the measurement wrote, and dd then filled to the byte.
		{"0 left, user", 10 * gib, 10 * gib, imageRootResv, false, false, 959206},
		{"64 MiB left, user", 10 * gib, 10*gib - 64*mib, imageRootResv, false, false, 942822},
		{"1 GiB left, user", 10 * gib, 9 * gib, imageRootResv, false, false, 697062},
		{"0 left, root", 10 * gib, 10 * gib, imageRootResv, true, false, 1011634},
		{"64 MiB left, root", 10 * gib, 10*gib - 64*mib, imageRootResv, true, false, 995250},
		{"1 GiB left, root", 10 * gib, 9 * gib, imageRootResv, true, false, 749490},
		{"0 left, no root reserve", 10 * gib, 10 * gib, 0, false, false, 1011634},
		{"64 MiB left, no root reserve", 10 * gib, 10*gib - 64*mib, 0, false, false, 995250},
		{"1 GiB left, no root reserve", 10 * gib, 9 * gib, 0, false, false, 749490},
		// A checkout takes commitRoom past the limit.
		{"0 left, checkout", 10 * gib, 10 * gib, imageRootResv, false, true, 828134},
		{"1 GiB less the commit room left, checkout", 10 * gib, 9*gib + commitRoom, imageRootResv, false, true, 697062},
		{"the commit room used, checkout", 10 * gib, 10*gib + commitRoom, imageRootResv, false, true, 959206},
		{"over the limit", 10 * gib, 11 * gib, imageRootResv, false, true, 959206},
		{"limit lifted", 0, 11 * gib, imageRootResv, false, true, imageReserve},
		{"more left than the disk has free", 10 * gib, 2 * gib, imageRootResv, false, true, imageReserve},
	} {
		d := disk(c.rootReserved, c.checkout)
		got := reserves(c.limit, c.used, c.agentRoot, []budgetDisk{d}, []unix.Statfs_t{d.then})[0]
		if got != c.want {
			t.Errorf("%s: reserve %d, want %d", c.name, got, c.want)
		}
		if got >= imageBlocks {
			t.Errorf("%s: reserve %d, which the kernel refuses for a filesystem of %d blocks", c.name, got, imageBlocks)
		}
	}
	// 64 MiB written to another disk since the budget arrived is 64 MiB
	// less on this one.
	this, other := disk(imageRootResv, false), disk(imageRootResv, true)
	got := reserves(10*gib, 9*gib, false, []budgetDisk{this, other}, []unix.Statfs_t{this.then, imageStatfs(imageFree-16384, imageRootResv, imageReserve)})
	if got[0] != 697062+16384 {
		t.Errorf("after 64 MiB on another disk the reserve is %d, want %d", got[0], 697062+16384)
	}
}

// fakeExt4 is a mounted filesystem of the measured image as statfs and its
// reserved_clusters file show it; one that is xfs has no such file.
type fakeExt4 struct {
	free, rootReserved, reserve int64
	xfs                         bool
	writes                      int
}

// avail is what a writer that is not root finds free, in MiB.
func (f *fakeExt4) avail() int64 {
	return max(f.free-f.rootReserved-f.reserve, 0) * 4096 >> 20
}

// fakeBudget is a disk budget over fakes, each mounted at /mnt/<name>.
func fakeBudget(t *testing.T, checkouts []string, fakes map[string]*fakeExt4) *diskBudget {
	t.Helper()
	var disks []budgetDisk
	for name := range fakes {
		disks = append(disks, budgetDisk{path: "/mnt/" + name, reserve: "/sys/fs/ext4/" + name + "/reserved_clusters", checkout: slices.Contains(checkouts, name)})
	}
	b := newDiskBudget(disks)
	b.statfs = func(path string, st *unix.Statfs_t) error {
		f, ok := fakes[strings.TrimPrefix(path, "/mnt/")]
		if !ok {
			return unix.ENOENT
		}
		*st = imageStatfs(f.free, f.rootReserved, f.reserve)
		return nil
	}
	ext4 := func(file string) (*fakeExt4, bool) {
		f, ok := fakes[filepath.Base(filepath.Dir(file))]
		return f, ok && !f.xfs
	}
	b.readFile = func(file string) ([]byte, error) {
		f, ok := ext4(file)
		if !ok {
			return nil, fs.ErrNotExist
		}
		return []byte(strconv.FormatInt(f.reserve, 10) + "\n"), nil
	}
	b.writeFile = func(file string, data []byte) error {
		f, ok := ext4(file)
		if !ok {
			t.Errorf("wrote %s, which is not ext4's", file)
			return fs.ErrNotExist
		}
		v, err := strconv.ParseInt(string(data), 10, 64)
		if err != nil || v < 0 || v >= imageBlocks {
			return unix.EINVAL
		}
		f.reserve = v
		f.writes++
		return nil
	}
	return b
}

func TestDiskBudgetFollowsEveryDisksGrowthWithinATick(t *testing.T) {
	t.Parallel()
	image := func() *fakeExt4 {
		return &fakeExt4{free: imageFree, rootReserved: imageRootResv, reserve: imageReserve}
	}
	root, data, checkout := image(), image(), image()
	xfs := &fakeExt4{free: imageFree, xfs: true}
	b := fakeBudget(t, []string{"checkout", "xfs"}, map[string]*fakeExt4{"root": root, "data": data, "checkout": checkout, "xfs": xfs})
	b.setAgent("1000:1000")
	writes := func() int { return root.writes + data.writes + checkout.writes }
	want := func(step string, rootData, checkoutMiB int64) {
		t.Helper()
		if b.failed != "" {
			t.Errorf("%s: %s", step, b.failed)
		}
		for name, c := range map[string]struct {
			f    *fakeExt4
			want int64
		}{"root": {root, rootData}, "data": {data, rootData}, "checkout": {checkout, checkoutMiB}} {
			if got := c.f.avail(); got != c.want {
				t.Errorf("%s: %s gives the session's user %d MiB, want %d", step, name, got, c.want)
			}
		}
	}
	const mib = 1 << 20 >> 12

	b.tick()
	if writes() != 0 {
		t.Fatal("the loop set a reserve before a budget arrived")
	}
	if err := b.set(10<<30, 9<<30); err != nil {
		t.Fatal(err)
	}
	want("a budget with 1 GiB left", 1024, 1536)
	data.free -= 256 * mib
	b.tick()
	want("256 MiB written to /tmp", 768, 1280)
	xfs.free -= 128 * mib
	b.tick()
	want("128 MiB written to a disk that is not ext4", 640, 1152)
	data.free -= 640 * mib
	b.tick()
	want("/tmp at the limit, the commit room left in the checkout", 0, 512)
	data.free -= 1024 * mib
	b.tick()
	want("past the limit", 0, 0)
	data.free += (1024 + 640 + 256) * mib
	b.tick()
	want("/tmp emptied", 896, 1408)
	before := writes()
	b.tick()
	if writes() != before {
		t.Error("a tick that changed nothing wrote a reserve")
	}
	data.reserve = imageReserve
	b.tick()
	want("data remounted", 896, 1408)

	b.setAgent("0")
	b.tick()
	if got := checkout.free - checkout.reserve; got != 1408*mib {
		t.Errorf("a root session finds %d blocks free in the checkout, want %d", got, 1408*mib)
	}
	if err := b.set(0, 0); err != nil {
		t.Fatal(err)
	}
	for name, f := range map[string]*fakeExt4{"root": root, "data": data, "checkout": checkout} {
		if f.reserve != imageReserve {
			t.Errorf("with the limit lifted %s reserves %d blocks, want the %d it had", name, f.reserve, imageReserve)
		}
	}
}

// A budget the server does not renew is dropped once it is diskBudgetTTL
// old: every reserve goes back to what it was, until a new budget arrives.
// So is one that arrives after the lift that should have ended it, as a
// renewal whose caller gave up can.
func TestADiskBudgetNobodyRenewsIsDropped(t *testing.T) {
	t.Parallel()
	root := &fakeExt4{free: imageFree, rootReserved: imageRootResv, reserve: imageReserve}
	checkout := &fakeExt4{free: imageFree, rootReserved: imageRootResv, reserve: imageReserve}
	b := fakeBudget(t, []string{"checkout"}, map[string]*fakeExt4{"root": root, "checkout": checkout})
	b.setAgent("1000:1000")
	clock := time.Now()
	b.now = func() time.Time { return clock }
	held := func(step string, want bool) {
		t.Helper()
		if got := root.reserve != imageReserve && checkout.reserve != imageReserve; got != want {
			t.Errorf("%s: reserves %d and %d, held %v; want held %v", step, root.reserve, checkout.reserve, got, want)
		}
	}
	for _, limit := range []int64{10 << 30, 0, 10 << 30} {
		if err := b.set(limit, 10<<30); err != nil {
			t.Fatal(err)
		}
	}
	clock = clock.Add(diskBudgetTTL - time.Second)
	b.tick()
	held("a budget just short of its age", true)
	clock = clock.Add(time.Second)
	b.tick()
	held("a budget nobody renewed", false)
	writes := root.writes + checkout.writes
	b.tick()
	if root.writes+checkout.writes != writes {
		t.Error("a dropped budget was written again")
	}
	if err := b.set(10<<30, 10<<30); err != nil {
		t.Fatal(err)
	}
	held("a new budget", true)
}

// A reserve that cannot be set or restored fails the call that asked for it.
func TestADiskBudgetThatCannotBeSetFailsTheCall(t *testing.T) {
	t.Parallel()
	root := &fakeExt4{free: imageFree, rootReserved: imageRootResv, reserve: imageReserve}
	b := fakeBudget(t, nil, map[string]*fakeExt4{"root": root})
	write := b.writeFile
	b.writeFile = func(string, []byte) error { return unix.EIO }
	if err := b.set(10<<30, 10<<30); !errors.Is(err, unix.EIO) {
		t.Errorf("a budget whose reserve cannot be written = %v, want %v", err, unix.EIO)
	}
	b.writeFile = write
	if err := b.set(10<<30, 10<<30); err != nil {
		t.Fatal(err)
	}
	b.writeFile = func(string, []byte) error { return unix.EIO }
	if err := b.set(0, 0); !errors.Is(err, unix.EIO) {
		t.Errorf("a lift whose reserve cannot be restored = %v, want %v", err, unix.EIO)
	}
}

// A filesystem whose block size reads 0, as one mounted over a disk's path
// can, keeps the reserve it had and takes nothing from the others.
func TestADiskWithNoBlockSizeIsLeftAlone(t *testing.T) {
	t.Parallel()
	held := budgetDisk{firstSeen: imageReserve, rootReserved: imageRootResv, then: imageStatfs(imageFree, imageRootResv, imageReserve)}
	odd := budgetDisk{checkout: true, firstSeen: 7, then: unix.Statfs_t{Bfree: 100}}
	got := reserves(10<<30, 9<<30, false, []budgetDisk{held, odd}, []unix.Statfs_t{held.then, {Bfree: 50}})
	if got[0] != 697062 || got[1] != 7 {
		t.Fatalf("reserves = %v; want %d for the disk held to the budget and 7, its own, for the one of block size 0", got, 697062)
	}
}

// A reserve that keeps failing to be set fails the same way at every pass,
// however far the disks moved, so it is logged once.
func TestAFailingReserveFailsAlikeAtEveryPass(t *testing.T) {
	t.Parallel()
	data := &fakeExt4{free: imageFree, rootReserved: imageRootResv, reserve: imageReserve}
	other := &fakeExt4{free: imageFree, xfs: true}
	b := fakeBudget(t, nil, map[string]*fakeExt4{"data": data, "other": other})
	if err := b.set(10<<30, 9<<30); err != nil {
		t.Fatal(err)
	}
	b.writeFile = func(string, []byte) error { return unix.EIO }
	other.free -= 4096
	b.tick()
	first := b.failed
	other.free -= 4096
	b.tick()
	if first == "" || b.failed != first {
		t.Fatalf("failures %q, then %q; want one that does not change as the disk fills", first, b.failed)
	}
}

// The measured XFS image of CLO-566 (E1): 4 GiB of 4 KiB blocks, statfs
// right after the mount showing 952923 free beside the 8192 its reserved
// block pool holds.
const (
	xfsBlocks  = 1048576
	xfsFree    = 952923 + xfsDefault
	xfsDefault = 8192
)

// fakeXFS is an XFS filesystem as statfs and its reserved block pool show
// it: free blocks, of which the pool holds what it can of resblks, as the
// kernel takes for the pool the blocks freed while it is short.
type fakeXFS struct {
	free, resblks int64
	sets          int
	// overAsked records a pool asked for more than the free blocks.
	overAsked bool
}

func (f *fakeXFS) held() int64 { return min(f.resblks, f.free) }

// writable is what any writer, root included, finds free, in MiB.
func (f *fakeXFS) writable() int64 { return (f.free - f.held()) * 4096 >> 20 }

// addXFS adds to b the XFS filesystem f, mounted at /mnt/<name>.
func addXFS(t *testing.T, b *diskBudget, name string, f *fakeXFS, checkout bool) {
	t.Helper()
	path := "/mnt/" + name
	b.disks = append(b.disks, budgetDisk{path: path, reserve: "/sys/fs/ext4/" + name + "/reserved_clusters", xfs: true, checkout: checkout})
	statfs := b.statfs
	b.statfs = func(p string, st *unix.Statfs_t) error {
		if p != path {
			return statfs(p, st)
		}
		free := uint64(f.free - f.held())
		*st = unix.Statfs_t{Bsize: 4096, Blocks: xfsBlocks, Bfree: free, Bavail: free}
		return nil
	}
	b.pool = func(p string, blocks *uint64) (xfsResblks, error) {
		if p != path {
			t.Errorf("asked the pool of %s, which is not XFS", p)
			return xfsResblks{}, unix.ENOTTY
		}
		if blocks != nil {
			if int64(*blocks) > f.free && int64(*blocks) != xfsDefault {
				f.overAsked = true
			}
			f.resblks = int64(*blocks)
			f.sets++
		}
		return xfsResblks{Resblks: uint64(f.resblks), Avail: uint64(f.held())}, nil
	}
}

// The pool that leaves what is left of the limit writable is the pool and
// the free blocks less that, as measured; root finds no more than anyone,
// and a pool is never asked for more than the pool and the free blocks.
func TestXFSPoolsLeaveWhatIsLeftOfTheLimit(t *testing.T) {
	t.Parallel()
	const gib, mib = int64(1 << 30), int64(1 << 20)
	for _, c := range []struct {
		name        string
		limit, used int64
		free        int64
		checkout    bool
		want        int64
	}{
		// E1's values, which dd then filled to within a write.
		{"0 left", 10 * gib, 10 * gib, xfsFree, false, xfsFree},
		{"64 MiB left", 10 * gib, 10*gib - 64*mib, xfsFree, false, xfsFree - 16384},
		{"1 GiB left", 10 * gib, 9 * gib, xfsFree, false, xfsFree - 262144},
		{"0 left, checkout", 10 * gib, 10 * gib, xfsFree, true, xfsFree - 131072},
		{"limit lifted", 0, 11 * gib, xfsFree, true, xfsDefault},
		{"more left than the disk has free", 10 * gib, 2 * gib, xfsFree, false, xfsDefault},
		{"fewer free than the pool at its mount", 10 * gib, 10 * gib, 5000, false, 5000},
	} {
		for _, root := range []bool{false, true} {
			d := budgetDisk{xfs: true, checkout: c.checkout, firstSeen: xfsDefault, then: unix.Statfs_t{Bsize: 4096, Blocks: xfsBlocks, Bfree: uint64(c.free)}}
			if got := reserves(c.limit, c.used, root, []budgetDisk{d}, []unix.Statfs_t{d.then})[0]; got != c.want {
				t.Errorf("%s, root %t: pool %d, want %d", c.name, root, got, c.want)
			}
		}
	}
}

// An XFS checkout disk is held to what is left of the limit as an ext4
// disk is: the blocks its pool holds count as nobody's writes, growth on
// another disk takes room from it, the pool is never asked for more than
// it and the free blocks hold, a remount's default is replaced, and a lift
// or a budget nobody renews gives it back its mount's pool.
func TestDiskBudgetHoldsAnXFSCheckoutDisk(t *testing.T) {
	t.Parallel()
	data := &fakeExt4{free: imageFree, rootReserved: imageRootResv, reserve: imageReserve}
	b := fakeBudget(t, nil, map[string]*fakeExt4{"data": data})
	checkout := &fakeXFS{free: xfsFree, resblks: xfsDefault}
	addXFS(t, b, "checkout", checkout, true)
	b.setAgent("1000:1000")
	clock := time.Now()
	b.now = func() time.Time { return clock }
	want := func(step string, dataMiB, checkoutMiB int64) {
		t.Helper()
		if b.failed != "" {
			t.Errorf("%s: %s", step, b.failed)
		}
		if got := data.avail(); got != dataMiB {
			t.Errorf("%s: data gives %d MiB, want %d", step, got, dataMiB)
		}
		if got := checkout.writable(); got != checkoutMiB {
			t.Errorf("%s: the XFS checkout gives %d MiB, want %d", step, got, checkoutMiB)
		}
		if checkout.overAsked {
			t.Errorf("%s: the pool was asked for more than it and the free blocks hold", step)
		}
	}
	const mib = 1 << 20 >> 12

	if err := b.set(10<<30, 9<<30); err != nil {
		t.Fatal(err)
	}
	want("a budget with 1 GiB left", 1024, 1536)
	data.free -= 256 * mib
	b.tick()
	want("256 MiB written to /tmp", 768, 1280)
	checkout.free -= 512 * mib
	b.tick()
	want("512 MiB written to the checkout", 256, 768)
	data.free -= 768 * mib
	b.tick()
	want("past the limit on /tmp", 0, 0)
	data.free += 1024 * mib
	b.tick()
	want("/tmp emptied", 512, 1024)
	checkout.resblks = xfsDefault
	b.tick()
	want("the checkout remounted", 512, 1024)
	if err := b.set(0, 0); err != nil {
		t.Fatal(err)
	}
	if checkout.resblks != xfsDefault {
		t.Errorf("the lift left the pool at %d, want its mount's %d", checkout.resblks, xfsDefault)
	}
	if err := b.set(10<<30, 10<<30); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(diskBudgetTTL)
	b.tick()
	if checkout.resblks != xfsDefault {
		t.Errorf("a budget nobody renewed left the pool at %d, want its mount's %d", checkout.resblks, xfsDefault)
	}
}

// On a real XFS filesystem, as root, the pool stops writes within a write
// of what is left of the limit, a delete makes room again, and a lift
// gives the filesystem back its pool.
func TestDiskBudgetHoldsARealXFSFilesystem(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a filesystem")
	}
	if _, err := exec.LookPath("mkfs.xfs"); err != nil {
		t.Skip("needs mkfs.xfs")
	}
	dir := t.TempDir()
	img, mnt := filepath.Join(dir, "disk.img"), filepath.Join(dir, "mnt")
	run := func(args ...string) string {
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("truncate", "-s", "1G", img)
	run("mkfs.xfs", "-q", img)
	if err := os.Mkdir(mnt, 0o755); err != nil {
		t.Fatal(err)
	}
	loop := run("losetup", "--find", "--show", img)
	t.Cleanup(func() { run("losetup", "--detach", loop) })
	run("mount", loop, mnt)
	t.Cleanup(func() { run("umount", mnt) })
	b := newDiskBudget([]budgetDisk{{path: mnt, xfs: true}})
	first, err := xfsPool(mnt, nil)
	if err != nil || first.Resblks == 0 {
		t.Fatalf("the mount's pool: %+v, %v", first, err)
	}
	const left = 64 << 20
	if err = b.set(1<<30, 1<<30-left); err != nil {
		t.Fatal(err)
	}
	fill := func() int64 {
		f, createErr := os.Create(filepath.Join(mnt, "fill"))
		if createErr != nil {
			t.Fatal(createErr)
		}
		defer func() { _ = f.Close() }()
		chunk, written := make([]byte, 1<<20), int64(0)
		for {
			n, writeErr := f.Write(chunk)
			written += int64(n)
			if errors.Is(writeErr, unix.ENOSPC) {
				return written
			}
			if writeErr != nil {
				t.Fatal(writeErr)
			}
		}
	}
	if written := fill(); written < left-(1<<20) || written > left {
		t.Errorf("writes stopped after %d bytes, want within a write of %d", written, left)
	}
	if err = os.Remove(filepath.Join(mnt, "fill")); err != nil {
		t.Fatal(err)
	}
	b.tick()
	if written := fill(); written < left-(1<<20) {
		t.Errorf("after the delete writes stopped after %d bytes, want about %d again", written, left)
	}
	if err = b.set(0, 0); err != nil {
		t.Fatal(err)
	}
	if pool, err := xfsPool(mnt, nil); err != nil || pool.Resblks != first.Resblks {
		t.Errorf("after the lift the pool is %+v, %v; want the mount's %d", pool, err, first.Resblks)
	}
}

// A tick that sees a filesystem free freedFlush or more since the last
// tick flushes it, off the tick and once at a time; growth, a smaller
// fall and a fall while its flush runs flush nothing.
func TestAFallInUseFlushesThatDisk(t *testing.T) {
	t.Parallel()
	data := &fakeExt4{free: imageFree, rootReserved: imageRootResv, reserve: imageReserve}
	b := fakeBudget(t, nil, map[string]*fakeExt4{"data": data})
	checkout := &fakeXFS{free: xfsFree, resblks: xfsDefault}
	addXFS(t, b, "checkout", checkout, true)
	started, release := make(chan string, 4), make(chan struct{})
	b.flush = func(path string) error {
		started <- path
		<-release
		return nil
	}
	flushed := func(step string, want ...string) {
		t.Helper()
		var got []string
		for {
			select {
			case p := <-started:
				got = append(got, p)
				continue
			case <-time.After(50 * time.Millisecond):
			}
			break
		}
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s: flushed %q, want %q", step, got, want)
		}
	}
	const mib = 1 << 20 >> 12
	if err := b.set(10<<30, 5<<30); err != nil {
		t.Fatal(err)
	}
	b.tick()
	flushed("the first tick")
	data.free -= 512 * mib
	b.tick()
	flushed("a write")
	data.free += 8 * mib
	checkout.free += 15 * mib
	b.tick()
	flushed("deletes under 16 MiB")
	data.free += 504 * mib
	checkout.free += 64 * mib
	b.tick()
	flushed("deletes of 504 and 64 MiB", "/mnt/checkout", "/mnt/data")
	data.free += 64 * mib
	b.tick()
	flushed("a delete while the flush runs")
	close(release)
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		b.mu.Lock()
		running := slices.ContainsFunc(b.disks, func(d budgetDisk) bool { return d.flushing })
		b.mu.Unlock()
		if !running {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the flushes did not end")
		}
	}
	data.free += 64 * mib
	b.tick()
	flushed("a delete once the flush ended", "/mnt/data")
}

// On real loop disks mounted with discard, as root, a flush once statfs
// shows a delete hands what it freed back to the disk's file within a
// second or so: ext4's and XFS's own discards come 5 to 35 seconds later.
func TestAFlushGivesFreedBlocksBackAtOnce(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a filesystem")
	}
	for _, mkfs := range [][]string{{"mkfs.ext4", "-q", "-F"}, {"mkfs.xfs", "-q"}} {
		t.Run(mkfs[0], func(t *testing.T) {
			if _, err := exec.LookPath(mkfs[0]); err != nil {
				t.Skipf("needs %s", mkfs[0])
			}
			dir := t.TempDir()
			img, mnt := filepath.Join(dir, "disk.img"), filepath.Join(dir, "mnt")
			run := func(args ...string) string {
				out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %v: %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			run("truncate", "-s", "1G", img)
			run(append(mkfs, img)...)
			if err := os.Mkdir(mnt, 0o755); err != nil {
				t.Fatal(err)
			}
			loop := run("losetup", "--find", "--show", img)
			t.Cleanup(func() { run("losetup", "--detach", loop) })
			run("mount", "-o", "discard", loop, mnt)
			t.Cleanup(func() { run("umount", mnt) })
			held := func() int64 {
				var st unix.Stat_t
				if err := unix.Stat(img, &st); err != nil {
					t.Fatal(err)
				}
				return st.Blocks * 512
			}
			free := func() int64 {
				var st unix.Statfs_t
				if err := unix.Statfs(mnt, &st); err != nil {
					t.Fatal(err)
				}
				return int64(st.Bfree) * st.Bsize
			}
			run("dd", "if=/dev/urandom", "of="+filepath.Join(mnt, "f"), "bs=1M", "count=64", "conv=fsync")
			before, freeBefore := held(), free()
			if err := os.Remove(filepath.Join(mnt, "f")); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(5 * time.Second); free() < freeBefore+48<<20; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("statfs never showed the delete")
				}
			}
			if err := flushFreed(mnt); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(3 * time.Second); held() > before-48<<20; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the disk's file holds %d MiB 3 seconds after the flush, %d before the delete; want the 64 MiB back", held()>>20, before>>20)
				}
			}
		})
	}
}
