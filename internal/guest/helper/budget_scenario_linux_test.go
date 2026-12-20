package helper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The KVM budget test's sequence on two real loop disks, as root: an ext4
// one as /tmp and an XFS one as a checkout, held by the real loop, whose
// host is the two image files' allocated blocks, renewed every second.
// Once the deletes have reached the host and a renewal says so, each disk
// gives what is left of the limit, and the checkout its commit room more:
// the pool and reserve sums drift nowhere across fills to the limit, a
// failed clone and the deletes.
func TestDiskBudgetFollowsTheHostAcrossAFullCheckout(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to mount a filesystem")
	}
	for _, tool := range []string{"mkfs.xfs", "mkfs.ext4"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("needs %s", tool)
		}
	}
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	type loopFS struct{ img, mnt, dev string }
	mount := func(name string, mkfs ...string) loopFS {
		fs := loopFS{img: filepath.Join(dir, name+".img"), mnt: filepath.Join(dir, name)}
		run("truncate", "-s", "2G", fs.img)
		run(append(mkfs, fs.img)...)
		if err := os.Mkdir(fs.mnt, 0o755); err != nil {
			t.Fatal(err)
		}
		fs.dev = run("losetup", "--find", "--show", fs.img)
		t.Cleanup(func() { run("losetup", "--detach", fs.dev) })
		run("mount", "-o", "discard", fs.dev, fs.mnt)
		t.Cleanup(func() { run("umount", fs.mnt) })
		return fs
	}
	tmp := mount("tmp", "mkfs.ext4", "-q", "-F")
	co := mount("co", "mkfs.xfs", "-q")
	b := newDiskBudget([]budgetDisk{
		{path: tmp.mnt, reserve: filepath.Join("/sys/fs/ext4", filepath.Base(tmp.dev), "reserved_clusters")},
		{path: co.mnt, xfs: true, checkout: true},
	})
	// The test writes as root, which the loop holds only for a root agent.
	b.setAgent("0")
	host := func() int64 {
		var total int64
		for _, img := range []string{tmp.img, co.img} {
			var st unix.Stat_t
			if err := unix.Stat(img, &st); err != nil {
				t.Fatal(err)
			}
			total += st.Blocks * 512
		}
		return total
	}
	run("sync")
	const room = 256 << 20
	limit := host() + room
	var mu sync.Mutex
	var trace []string
	var renewals int
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticks := time.NewTicker(diskBudgetInterval)
		defer ticks.Stop()
		renew := time.Now()
		for {
			select {
			case <-stop:
				return
			case <-ticks.C:
			}
			if time.Since(renew) < time.Second {
				b.tick()
				continue
			}
			renew = time.Now()
			used := host()
			if err := b.set(limit, used); err != nil {
				t.Errorf("renew: %v", err)
			}
			b.mu.Lock()
			line := fmt.Sprintf("host %d MiB of %d", used>>20, limit>>20)
			for _, d := range b.disks {
				var st unix.Statfs_t
				_ = unix.Statfs(d.path, &st)
				line += fmt.Sprintf(" | %s free %d avail %d then %d", filepath.Base(d.path), st.Bfree, st.Bavail, d.then.Bfree)
				if d.xfs {
					pool, _ := xfsPool(d.path, nil)
					line += fmt.Sprintf(" pool %d/%d", pool.Resblks, pool.Avail)
				}
			}
			b.mu.Unlock()
			mu.Lock()
			trace = append(trace, line)
			renewals++
			mu.Unlock()
		}
	}()
	defer func() {
		close(stop)
		<-stopped
		mu.Lock()
		defer mu.Unlock()
		if t.Failed() || testing.Verbose() {
			t.Logf("renewals:\n%s", strings.Join(trace, "\n"))
		}
	}()
	time.Sleep(1500 * time.Millisecond)
	fill := func(path string) int64 {
		// Direct writes keep this host's page cache, far larger than a
		// VM's, from lagging the measure behind the writer.
		out, _ := exec.Command("dd", "if=/dev/zero", "of="+path, "bs=1M", "count=2048", "oflag=direct").CombinedOutput()
		if !strings.Contains(string(out), "No space left on device") {
			t.Fatalf("a fill of %s: %s", path, out)
		}
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	t.Logf("/tmp took %d MiB", fill(filepath.Join(tmp.mnt, "fill"))>>20)
	t.Logf("the checkout took %d MiB", fill(filepath.Join(co.mnt, "fill"))>>20)
	run("sync")
	time.Sleep(3 * time.Second)
	small := filepath.Join(co.mnt, "small")
	_ = os.Mkdir(small, 0o755)
	for i := 0; ; i++ {
		f, err := os.Create(filepath.Join(small, fmt.Sprint(i)))
		if err != nil {
			t.Logf("names stopped after %d", i)
			break
		}
		_ = f.Close()
	}
	if out, err := exec.Command("cp", "-a", "--reflink=always", filepath.Join(co.mnt, "fill"), filepath.Join(co.mnt, "copy")).CombinedOutput(); err == nil {
		t.Logf("a clone at the limit worked: %s", out)
	}
	for _, p := range []string{filepath.Join(co.mnt, "fill"), small, filepath.Join(co.mnt, "copy"), filepath.Join(tmp.mnt, "fill")} {
		if err := os.RemoveAll(p); err != nil {
			t.Fatal(err)
		}
	}
	for deadline := time.Now().Add(time.Minute); host() > limit-2<<20; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the host still has %d MiB of a %d MiB limit a minute after the deletes", host()>>20, limit>>20)
		}
	}
	// A renewal measured before the deletes reached the host holds until
	// the next one.
	mu.Lock()
	after := renewals + 1
	mu.Unlock()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		mu.Lock()
		renewed := renewals > after
		mu.Unlock()
		if renewed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("no renewal came after the deletes reached the host")
		}
	}
	b.tick()
	b.mu.Lock()
	disks := slices.Clone(b.disks)
	b.mu.Unlock()
	for _, d := range disks {
		var st unix.Statfs_t
		if err := unix.Statfs(d.path, &st); err != nil {
			t.Fatal(err)
		}
		// What root may write: XFS keeps no share for root, and the pool is
		// out of statfs's free blocks; ext4's reserve is not.
		writable := int64(st.Bfree)
		if !d.xfs {
			reserve, _, err := b.reserveOf(d)
			if err != nil {
				t.Fatal(err)
			}
			writable -= reserve
		}
		want := limit - host()
		if d.checkout {
			want += commitRoom
		}
		if got := writable * st.Bsize; got < want-16<<20 || got > want+16<<20 {
			t.Errorf("after the deletes %s gives %d MiB, want about %d", d.path, got>>20, want>>20)
		}
	}
}
