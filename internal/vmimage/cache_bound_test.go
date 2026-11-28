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

func TestCachePoolKeepsAtMostThreeCaches(t *testing.T) {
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
	if err := f.stop("pool1", f.start("pool1", "b.img", 0xb2)); err != nil {
		t.Fatalf("promoting a third cache while sessions read through two: %v", err)
	}
	third := f.newest("pool1")
	if n, _ := f.held("pool1"); n != poolCaches || third.Path == second.Path {
		t.Fatalf("the pool holds %d caches, newest %s; want the two that sessions read through and a newer one", n, third.Path)
	}
	f.start("pool1", "more.img", 0x33)

	// Sessions read through all three caches: a fourth would stay with them.
	err := f.stop("pool1", f.start("pool1", "c.img", 0xc3))
	if err == nil || !strings.Contains(err.Error(), "skipped") {
		t.Errorf("promoting a fourth cache while sessions read through three = %v, want it skipped", err)
	}
	if n, _ := f.held("pool1"); n != poolCaches {
		t.Errorf("the pool holds %d caches, want %d", n, poolCaches)
	}
	if got := f.newest("pool1"); got.Path != third.Path {
		t.Errorf("a skipped promotion changed the pool's newest cache to %s, want %s", got.Path, third.Path)
	}
	if left, _ := os.ReadDir(f.s.tmpDir()); len(left) != 0 {
		t.Errorf("a skipped promotion left %d entries in the store's work directory", len(left))
	}
	if next := f.start("pool1", "next.img", 0x44); !sameFile(next.Backing, third.Path) {
		t.Errorf("a session started after the skipped promotion reads through %s, want the newest cache %s", next.Backing, third.Path)
	} else if err = DropCacheDisk(next.Path); err != nil {
		t.Fatal(err)
	}

	// The long session ends, and with it the last link to the older cache.
	if err = DropCacheDisk(long.Path); err != nil {
		t.Fatal(err)
	}
	copying := filepath.Join(t.TempDir(), "copying")
	afterCopy(t, "ls '"+filepath.Dir(first.Path)+"' > '"+copying+"'")
	if err = f.stop("pool1", f.start("pool1", "d.img", 0xd4)); err != nil {
		t.Fatalf("promoting once only two caches are read through: %v", err)
	}
	if held, readErr := os.ReadFile(copying); readErr != nil || strings.Contains(string(held), filepath.Base(first.Path)) {
		t.Errorf("while the next cache was copied the pool held %q (%v), want the cache no session reads through gone first", held, readErr)
	}
	fourth := f.newest("pool1")
	if fourth.Path == third.Path || !bytes.Equal(head(t, fourth.Path, 512), bytes.Repeat([]byte{0xd4}, 512)) {
		t.Errorf("the pool's newest cache is %s starting %x, want the stopped session's", fourth.Path, head(t, fourth.Path, 8))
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

// One session that never stops holds one of a pool's caches. The newest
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
		if n, _ := f.held("pool1"); n != 2 {
			t.Errorf("after session %d the pool holds %d caches, want the long session's and the newest", i, n)
		}
		last = newest
	}
	if !sameFile(long.Backing, first.Path) {
		t.Error("the cache the long session reads through was deleted")
	}
}

// A session that stays open holds an older cache while the sessions it
// launches overlap, so another VM is always on the newest. A session that
// started from the newest still replaces it, and the one before it empties.
func TestCachePoolMovesOnWhileSessionsOverlapUnderALongOne(t *testing.T) {
	f := newCachePoolFixture(t)
	if err := f.stop("pool1", f.start("pool1", "seed.img", 0)); err != nil {
		t.Fatal(err)
	}
	first := f.newest("pool1")
	long := f.start("pool1", "long.img", 0x11)
	if err := f.stop("pool1", f.start("pool1", "session-0.img", 0xa0)); err != nil {
		t.Fatal(err)
	}
	running := f.start("pool1", "session-1.img", 0xa1)
	for i := 2; i < 8; i++ {
		before := f.newest("pool1")
		next := f.start("pool1", fmt.Sprintf("session-%d.img", i), byte(0xa0+i))
		// Every second session started before the newest was replaced.
		fromNewest := sameFile(running.Backing, before.Path)
		if err := f.stop("pool1", running); err != nil {
			t.Errorf("session %d stops while session %d runs: %v", i-1, i, err)
		}
		if replaced := f.newest("pool1").Path != before.Path; replaced != fromNewest {
			t.Errorf("session %d started from the newest cache: %t; it stopped while session %d ran and replaced the newest: %t", i-1, fromNewest, i, replaced)
		}
		if n, _ := f.held("pool1"); n > poolCaches {
			t.Errorf("after session %d the pool holds %d caches, want at most %d", i-1, n, poolCaches)
		}
		running = next
	}
	if !sameFile(long.Backing, first.Path) {
		t.Error("the cache the long session reads through was deleted")
	}
}

// A session starts from the newest cache while another's is copied to
// replace it, and a long session holds an older one. The copy is published.
func TestCachePoolPublishesACopyASessionStartedDuring(t *testing.T) {
	f := newCachePoolFixture(t)
	if err := f.stop("pool1", f.start("pool1", "seed.img", 0)); err != nil {
		t.Fatal(err)
	}
	f.start("pool1", "long.img", 0x11)
	if err := f.stop("pool1", f.start("pool1", "a.img", 0xa1)); err != nil {
		t.Fatal(err)
	}
	before := f.newest("pool1")
	session := f.start("pool1", "session.img", 0xc3)

	copied, release := filepath.Join(t.TempDir(), "copied"), filepath.Join(t.TempDir(), "release")
	afterCopy(t, "touch '"+copied+"'; while [ ! -e '"+release+"' ]; do sleep 0.01; done")
	done := make(chan error, 1)
	go func() { done <- f.stop("pool1", session) }()
	for timeout := time.After(10 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(copied); err == nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the promotion ended before it copied: %v", err)
		case <-timeout:
			t.Fatal("the promotion did not start its copy")
		default:
		}
	}
	joined := f.start("pool1", "joined.img", 0x22)
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Errorf("promoting while a session started from the newest cache: %v", err)
	}
	if got := f.newest("pool1"); got.Path == before.Path || !bytes.Equal(head(t, got.Path, 512), bytes.Repeat([]byte{0xc3}, 512)) {
		t.Errorf("the pool's newest cache is %s starting %x, want the stopped session's", got.Path, head(t, got.Path, 8))
	}
	if n, _ := f.held("pool1"); n != poolCaches {
		t.Errorf("the pool holds %d caches, want %d", n, poolCaches)
	}
	if !sameFile(joined.Backing, before.Path) {
		t.Error("the cache the session that started during the copy reads through was deleted")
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
	f.start("pool1", "long.img", 0x10)
	if err := f.stop("pool1", f.start("pool1", "a.img", 0xa1)); err != nil {
		t.Fatal(err)
	}
	second := f.newest("pool1")
	stale := f.start("pool1", "stale.img", 0x11)
	if err := f.stop("pool1", f.start("pool1", "b.img", 0xb2)); err != nil {
		t.Fatal(err)
	}
	third := f.newest("pool1")
	f.start("pool1", "running.img", 0x22)
	session := f.start("pool1", "session.img", 0xc3)

	refused := f.retire(stale)
	if err := f.stop("pool1", session); err != nil {
		t.Fatalf("promoting while a stopped session still links an older cache: %v", err)
	}
	fourth := f.newest("pool1")
	if fourth.Path == third.Path || !bytes.Equal(head(t, fourth.Path, 512), bytes.Repeat([]byte{0xc3}, 512)) {
		t.Errorf("the pool's newest cache is %s starting %x, want the stopped session's", fourth.Path, head(t, fourth.Path, 8))
	}
	if err := f.s.PromoteCache("pool1", refused); err != nil {
		t.Errorf("promoting from a cache that is no longer the newest: %v", err)
	}
	if got := f.newest("pool1"); got.Path != fourth.Path {
		t.Errorf("a session that started from an older cache replaced the newest with %s", got.Path)
	}
	if n, _ := f.held("pool1"); n != poolCaches {
		t.Errorf("the pool holds %d caches, want %d", n, poolCaches)
	}
	if _, err := os.Stat(second.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the cache no session reads through any more was kept: %v", err)
	}
}

// Ten sessions of two members stop at once. Each pool already holds three
// caches, two that long sessions read through. One session's cache is copied;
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
		for i, long := range []string{"long.img", "longer.img"} {
			f.start(pool, long, byte(0x11+i))
			if err := f.stop(pool, f.start(pool, fmt.Sprintf("earlier-%d.img", i), byte(0x22+i))); err != nil {
				t.Fatal(err)
			}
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
