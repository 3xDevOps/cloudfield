package vmimage

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// cachePoolFixture is a store and the sessions of its cache pools, each a
// cache disk in dir.
type cachePoolFixture struct {
	t   *testing.T
	s   *Store
	dir string
}

func newCachePoolFixture(t *testing.T) cachePoolFixture {
	t.Helper()
	needTools(t, "mkfs.ext4", "cp", "qemu-img", "qemu-io")
	return cachePoolFixture{t: t, s: openStore(t, nil), dir: t.TempDir()}
}

// start makes a session's cache disk, which one over a cache then writes
// pattern to.
func (f cachePoolFixture) start(pool, name string, pattern byte) Disk {
	f.t.Helper()
	disk, err := f.s.NewCacheDisk(f.t.Context(), pool, filepath.Join(f.dir, pool+"-"+name))
	if err != nil {
		f.t.Fatal(err)
	}
	if disk.Format == FormatQcow2 {
		qemuWrite(f.t, disk.Path, pattern)
	}
	return disk
}

// retire takes the cache disk of a VM that stops for good, as the VM
// runtime does: linked into the store, then dropped.
func (f cachePoolFixture) retire(disk Disk) string {
	f.t.Helper()
	snapshot, err := f.s.SnapshotCache(disk)
	if err == nil {
		err = DropCacheDisk(disk.Path)
	}
	if err != nil {
		f.t.Fatal(err)
	}
	return snapshot
}

func (f cachePoolFixture) stop(pool string, disk Disk) error {
	f.t.Helper()
	return f.s.PromoteCache(pool, f.retire(disk))
}

func (f cachePoolFixture) newest(pool string) Base {
	f.t.Helper()
	newest, err := f.s.readNewest(filepath.Join(f.s.cachesDir(), pool))
	if err != nil {
		f.t.Fatal(err)
	}
	return newest
}

// held counts the caches a pool holds and the bytes they take on the host.
func (f cachePoolFixture) held(pool string) (int, int64) {
	f.t.Helper()
	n, size, err := cachesIn(filepath.Join(f.s.cachesDir(), pool))
	if err != nil {
		f.t.Fatal(err)
	}
	return n, size
}

func cachesIn(dir string) (int, int64, error) {
	files, err := filepath.Glob(filepath.Join(dir, "*.raw"))
	if err != nil {
		return 0, 0, err
	}
	var size int64
	for _, file := range files {
		info, err := os.Stat(file)
		if err != nil {
			return 0, 0, err
		}
		size += info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	return len(files), size, nil
}

// afterCopy makes every copy the store starts run script once it is written.
func afterCopy(t *testing.T, script string) {
	t.Helper()
	cp, err := exec.LookPath("cp")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err = os.WriteFile(filepath.Join(bin, "cp"), []byte("#!/bin/sh\n"+cp+" \"$@\" || exit\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestCachePoolKeepsAtMostTwoCaches(t *testing.T) {
	f := newCachePoolFixture(t)
	if err := f.stop("pool1", f.start("pool1", "seed.img", 0)); err != nil {
		t.Fatal(err)
	}
	first := f.newest("pool1")
	long := f.start("pool1", "long.img", 0x11)
	if err := f.stop("pool1", f.start("pool1", "a.img", 0xa1)); err != nil {
		t.Fatal(err)
	}
	second := f.newest("pool1")
	if n, _ := f.held("pool1"); n != 2 || second.Path == first.Path {
		t.Fatalf("the pool holds %d caches, newest %s; want the one the long session reads through and a newer one", n, second.Path)
	}
	other := f.start("pool1", "other.img", 0x22)

	// Sessions read through both caches: a third would stay with them.
	err := f.stop("pool1", f.start("pool1", "b.img", 0xb2))
	if err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Errorf("promoting a third cache while sessions read through two = %v, want it skipped", err)
	}
	if n, _ := f.held("pool1"); n != poolCaches {
		t.Errorf("the pool holds %d caches, want %d", n, poolCaches)
	}
	if got := f.newest("pool1"); got.Path != second.Path {
		t.Errorf("a skipped promotion changed the pool's newest cache to %s, want %s", got.Path, second.Path)
	}
	if left, _ := os.ReadDir(f.s.tmpDir()); len(left) != 0 {
		t.Errorf("a skipped promotion left %d entries in the store's work directory", len(left))
	}
	if next := f.start("pool1", "next.img", 0x33); !sameFile(next.Backing, second.Path) {
		t.Errorf("a session started after the skipped promotion reads through %s, want the newest cache %s", next.Backing, second.Path)
	} else if err = DropCacheDisk(next.Path); err != nil {
		t.Fatal(err)
	}

	// The long session ends, and with it the last link to the older cache.
	if err = DropCacheDisk(long.Path); err != nil {
		t.Fatal(err)
	}
	copying := filepath.Join(t.TempDir(), "copying")
	afterCopy(t, "ls '"+filepath.Dir(first.Path)+"' > '"+copying+"'")
	if err = f.stop("pool1", f.start("pool1", "c.img", 0xc3)); err != nil {
		t.Fatalf("promoting once only one cache is read through: %v", err)
	}
	if held, readErr := os.ReadFile(copying); readErr != nil || strings.Contains(string(held), filepath.Base(first.Path)) {
		t.Errorf("while the next cache was copied the pool held %q (%v), want the cache no session reads through gone first", held, readErr)
	}
	third := f.newest("pool1")
	if third.Path == second.Path || !bytes.Equal(head(t, third.Path, 512), bytes.Repeat([]byte{0xc3}, 512)) {
		t.Errorf("the pool's newest cache is %s starting %x, want the stopped session's", third.Path, head(t, third.Path, 8))
	}
	if n, _ := f.held("pool1"); n != poolCaches {
		t.Errorf("the pool holds %d caches, want %d", n, poolCaches)
	}
	if _, err = os.Stat(first.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the cache no session reads through any more was kept: %v", err)
	}
	if !sameFile(other.Backing, second.Path) {
		t.Errorf("the cache a running session reads through was deleted")
	}
}

// One session that never stops holds one of a pool's two caches. The other
// still moves on with every session that stops.
func TestCachePoolMovesOnWhileALongSessionHoldsAnOlderCache(t *testing.T) {
	f := newCachePoolFixture(t)
	if err := f.stop("pool1", f.start("pool1", "seed.img", 0)); err != nil {
		t.Fatal(err)
	}
	first := f.newest("pool1")
	long := f.start("pool1", "long.img", 0x11)
	last := first
	for i, pattern := range []byte{0xa1, 0xb2, 0xc3} {
		if err := f.stop("pool1", f.start("pool1", fmt.Sprintf("session-%d.img", i), pattern)); err != nil {
			t.Fatalf("session %d: %v", i, err)
		}
		newest := f.newest("pool1")
		if newest.Path == last.Path || !bytes.Equal(head(t, newest.Path, 512), bytes.Repeat([]byte{pattern}, 512)) {
			t.Errorf("after session %d the pool's newest cache is %s starting %x, want that session's", i, newest.Path, head(t, newest.Path, 8))
		}
		if n, _ := f.held("pool1"); n != poolCaches {
			t.Errorf("after session %d the pool holds %d caches, want %d", i, n, poolCaches)
		}
		last = newest
	}
	if !sameFile(long.Backing, first.Path) {
		t.Error("the cache the long session reads through was deleted")
	}
}

// A stopped session that started from an older cache holds a link to it
// until its promotion is refused. That link is no disk reading through the
// cache, so it does not cost a session that stops with it its promotion.
func TestCachePoolDoesNotCountAStoppedSessionAsAReader(t *testing.T) {
	f := newCachePoolFixture(t)
	if err := f.stop("pool1", f.start("pool1", "seed.img", 0)); err != nil {
		t.Fatal(err)
	}
	first := f.newest("pool1")
	stale := f.start("pool1", "stale.img", 0x11)
	if err := f.stop("pool1", f.start("pool1", "a.img", 0xa1)); err != nil {
		t.Fatal(err)
	}
	second := f.newest("pool1")
	f.start("pool1", "running.img", 0x22)
	session := f.start("pool1", "session.img", 0xc3)

	refused := f.retire(stale)
	if err := f.stop("pool1", session); err != nil {
		t.Fatalf("promoting while a stopped session still links the older cache: %v", err)
	}
	third := f.newest("pool1")
	if third.Path == second.Path || !bytes.Equal(head(t, third.Path, 512), bytes.Repeat([]byte{0xc3}, 512)) {
		t.Errorf("the pool's newest cache is %s starting %x, want the stopped session's", third.Path, head(t, third.Path, 8))
	}
	if err := f.s.PromoteCache("pool1", refused); err != nil {
		t.Errorf("promoting from a cache that is no longer the newest: %v", err)
	}
	if got := f.newest("pool1"); got.Path != third.Path {
		t.Errorf("a session that started from an older cache replaced the newest with %s", got.Path)
	}
	if n, _ := f.held("pool1"); n != poolCaches {
		t.Errorf("the pool holds %d caches, want %d", n, poolCaches)
	}
	if _, err := os.Stat(first.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the cache no session reads through any more was kept: %v", err)
	}
}

// Ten sessions of two members stop at once. Each pool already holds two
// caches, one a long session reads through. One session's cache is copied;
// the others are refused while it copies, so nothing of theirs waits.
func TestCachePromotionsCopyOneAtATime(t *testing.T) {
	f := newCachePoolFixture(t)
	pools := []string{"pool1", "pool2"}
	before := map[string]Base{}
	var snapshots [][2]string
	for _, pool := range pools {
		if err := f.stop(pool, f.start(pool, "seed.img", 0)); err != nil {
			t.Fatal(err)
		}
		f.start(pool, "long.img", 0x11)
		if err := f.stop(pool, f.start(pool, "first.img", 0x22)); err != nil {
			t.Fatal(err)
		}
		before[pool] = f.newest(pool)
		var sessions []Disk
		for i := range 5 {
			sessions = append(sessions, f.start(pool, fmt.Sprintf("session-%d.img", i), byte(0xa0+i)))
		}
		for _, session := range sessions {
			snapshots = append(snapshots, [2]string{pool, f.retire(session)})
		}
	}

	// A copy lasts until the test lets it end.
	release := filepath.Join(t.TempDir(), "release")
	afterCopy(t, "while [ ! -e '"+release+"' ]; do sleep 0.01; done")

	// most is the most a sample found at one moment.
	type most struct {
		copying, caches int
		size            int64
		err             error
	}
	done, sampled := make(chan struct{}), make(chan most)
	go func() {
		var seen most
		for {
			select {
			case <-done:
				sampled <- seen
				return
			default:
			}
			copying := map[string]bool{}
			for _, work := range []string{"top.qcow2", "disk.raw"} {
				files, _ := filepath.Glob(filepath.Join(f.s.tmpDir(), "snapshot-*", work))
				for _, file := range files {
					copying[filepath.Dir(file)] = true
				}
			}
			seen.copying = max(seen.copying, len(copying))
			// The store changes a pool under its lock.
			f.s.mu.Lock()
			for _, pool := range pools {
				n, size, err := cachesIn(filepath.Join(f.s.cachesDir(), pool))
				seen.caches, seen.size, seen.err = max(seen.caches, n), max(seen.size, size), errors.Join(seen.err, err)
			}
			f.s.mu.Unlock()
			time.Sleep(time.Millisecond)
		}
	}()
	type result struct {
		pool string
		err  error
	}
	results := make(chan result, len(snapshots))
	for _, snapshot := range snapshots {
		go func() { results <- result{snapshot[0], f.s.PromoteCache(snapshot[0], snapshot[1])} }()
	}
	timeout := time.After(10 * time.Second)
	refused := 0
waiting:
	for ; refused < len(snapshots)-1; refused++ {
		select {
		case r := <-results:
			if r.err == nil || !strings.Contains(r.err.Error(), "skipped") {
				t.Errorf("a promotion of %s while another copies = %v, want it skipped", r.pool, r.err)
			}
		case <-timeout:
			t.Errorf("%d promotions wait while one copies, want each refused at once", len(snapshots)-1-refused)
			break waiting
		}
	}
	if left, _ := os.ReadDir(f.s.tmpDir()); len(left) != 1 {
		t.Errorf("while one promotion copies the store's work directory holds %d snapshots, want that one's", len(left))
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	promoted := map[string]int{}
	for ; refused < len(snapshots); refused++ {
		switch r := <-results; {
		case r.err == nil:
			promoted[r.pool]++
		case !strings.Contains(r.err.Error(), "skipped"):
			t.Errorf("promoting %s: %v", r.pool, r.err)
		}
	}
	close(done)
	seen := <-sampled
	if seen.err != nil {
		t.Error(seen.err)
	}
	if seen.copying != 1 {
		t.Errorf("%d promotions were copying at one moment, want one", seen.copying)
	}
	if seen.caches > poolCaches || seen.size > poolCaches*cacheLimit {
		t.Errorf("a pool held %d caches of %d bytes at one moment, want at most %d of %d bytes each", seen.caches, seen.size, poolCaches, cacheLimit)
	}
	if promoted["pool1"]+promoted["pool2"] != 1 {
		t.Errorf("%d sessions of pool1 and %d of pool2 were promoted, want the one that copied", promoted["pool1"], promoted["pool2"])
	}
	for _, pool := range pools {
		n, size := f.held(pool)
		if n != poolCaches || size > poolCaches*cacheLimit {
			t.Errorf("%s holds %d caches of %d bytes, want %d caches", pool, n, size, poolCaches)
		}
		newest := f.newest(pool)
		if replaced := newest.Path != before[pool].Path && head(t, newest.Path, 1)[0]&0xf0 == 0xa0; replaced != (promoted[pool] == 1) {
			t.Errorf("%s promoted %d sessions and its newest cache is %s starting %x, was %s", pool, promoted[pool], newest.Path, head(t, newest.Path, 8), before[pool].Path)
		}
		if promoted[pool] == 1 {
			continue
		}
		// The copy has ended, so the member whose sessions were refused is next.
		if err := f.stop(pool, f.start(pool, "later.img", 0xb7)); err != nil {
			t.Errorf("promoting a session of %s once no other copies: %v", pool, err)
		}
		if got := f.newest(pool); got.Path == before[pool].Path {
			t.Errorf("%s still has the newest cache it had before", pool)
		}
	}
	if left, _ := os.ReadDir(f.s.tmpDir()); len(left) != 0 {
		t.Errorf("the promotions left %d entries in the store's work directory", len(left))
	}
}
