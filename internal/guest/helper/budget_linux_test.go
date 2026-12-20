package helper

import (
	"errors"
	"io/fs"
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
