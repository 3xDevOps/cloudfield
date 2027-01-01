//go:build kvm

package vm

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// TestKVMTrimCacheFreesHostBlocks fills a session's cache disk with Go build
// cache entries last used 3 hours ago and one in use, then has the guest
// trim it to nothing: the old entries go, the one in use stays, and the
// host has the blocks back through discard.
func TestKVMTrimCacheFreesHostBlocks(t *testing.T) {
	e := kvmEngine(t)
	src := filepath.Join(e.root, "..", "src-trim")
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	pool := runtime.Mount{HostPath: filepath.Join(src, "pool"), ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	if err := os.MkdirAll(pool.HostPath, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(e.root, imagesDir, "caches", cachePool(pool))) })
	const key = "run-vmtrim"
	kvmUserSession(t, e, key, pool)
	held := func() int64 {
		t.Helper()
		info, err := os.Stat(e.path(key, cacheDisk))
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	before := held()
	fill := "mkdir -p /cloudfield-cache/go-build/ab && for i in 1 2 3 4; do head -c 67108864 /dev/urandom > /cloudfield-cache/go-build/ab/old$i-a; done && touch -d @$(( $(date +%s) - 10800 )) /cloudfield-cache/go-build/ab/old* && echo in-use > /cloudfield-cache/go-build/ab/new-a && sync && echo filled"
	if out, code := vmRun(t, e, key, fill); code != 0 || !strings.Contains(out, "filled") {
		t.Fatalf("fill the cache: %d %q", code, out)
	}
	if grown := held() - before; grown < 200<<20 {
		t.Fatalf("the cache disk grew %d MiB for 256 MiB written", grown>>20)
	}
	if err := e.trimCache(t.Context(), key, 0); err != nil {
		t.Fatal(err)
	}
	if out, code := vmRun(t, e, key, "sync && ls /cloudfield-cache/go-build/ab"); code != 0 || strings.TrimSpace(out) != "new-a" {
		t.Errorf("after the trim the cache holds %d %q, want only new-a", code, out)
	}
	deadline := time.Now().Add(30 * time.Second)
	for held()-before > 64<<20 {
		if time.Now().After(deadline) {
			t.Fatalf("after the trim the cache disk takes %d MiB more than before the fill", (held()-before)>>20)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

// TestKVMTrimCacheKeepsTheInheritedEntries starts a session over a promoted
// cache, has it add Go build entries and another tool's files, and sleeps
// and wakes it. A trim then counts both, deletes only the session's own old
// Go entries, though the inherited ones are older, and the layer's file on
// the host shrinks. A trim that finds nothing to delete, over inherited
// directories last read days ago, leaves the layer as it was.
func TestKVMTrimCacheKeepsTheInheritedEntries(t *testing.T) {
	e := kvmEngine(t)
	src := filepath.Join(e.root, "..", "src-trimown")
	t.Cleanup(func() { _ = os.RemoveAll(src) })
	pool := runtime.Mount{HostPath: filepath.Join(src, "pool"), ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	if err := os.MkdirAll(pool.HostPath, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Join(e.root, imagesDir, "caches", cachePool(pool))) })
	run := func(key, script string) string {
		t.Helper()
		out, code := vmRun(t, e, key, "cd /cloudfield-cache && "+script+" && sync && echo ran")
		if code != 0 || !strings.HasSuffix(out, "ran\n") {
			t.Fatalf("%s in %s: %d %q", script, key, code, out)
		}
		return strings.TrimSuffix(out, "ran\n")
	}
	const seed, key = "run-vmtrimseed", "run-vmtrimown"
	kvmUserSession(t, e, seed, pool)
	run(seed, "seq -f dir%g 10000 | xargs mkdir && seq -f dir%g 10000 | xargs touch -a -d @$(( $(date +%s) - 259200 ))")
	run(seed, "mkdir -p go-build/ab && for i in 1 2; do head -c 67108864 /dev/urandom > go-build/ab/warm$i-d; done && touch -d @$(( $(date +%s) - 36000 )) go-build/ab/warm* && sleep 2")
	if err := e.stop(t.Context(), seed, 2*time.Second); err != nil {
		t.Fatal(err)
	}
	e.promotions.Wait()

	kvmUserSession(t, e, key, pool)
	held := func() int64 {
		t.Helper()
		info, err := os.Stat(e.path(key, cacheDisk))
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	if rec, err := e.load(key); err != nil || rec.Cache.CacheSince() == 0 {
		t.Fatalf("the session's cache disk is %+v, %v; want one over the promoted cache", rec.Cache, err)
	}
	// By length: XFS counts blocks it holds ready past what was written.
	length := func() int64 {
		t.Helper()
		info, err := os.Stat(e.path(key, cacheDisk))
		if err != nil {
			t.Fatal(err)
		}
		return info.Size()
	}
	run(key, "true")
	idle := length()
	if err := e.trimCache(t.Context(), key, 1<<20); err != nil {
		t.Fatal(err)
	}
	run(key, "true")
	grew := length() - idle
	t.Logf("a trim that deleted nothing grew the cache disk %d KiB", grew>>10)
	if grew > 1<<20 {
		t.Errorf("a trim that deleted nothing grew the cache disk %d KiB, want at most 1024", grew>>10)
	}
	before := held()
	// 256 MiB in large entries, about 32 MiB in 2000 small ones, 64 MiB of bun's.
	run(key, `mkdir -p go-build/cd bun && for i in 1 2 3 4; do head -c 67108864 /dev/urandom > go-build/cd/big$i-d; done &&
for i in $(seq 2000); do head -c 16384 /dev/urandom > go-build/cd/small$i-d; done && head -c 67108864 /dev/urandom > bun/pkg &&
now=$(date +%s) && touch -d @$((now - 14400)) go-build/cd/big* && find go-build/cd -name 'small*' -exec touch -d @$((now - 10800)) {} + && echo in-use > go-build/cd/new-a`)
	grown := held() - before
	if grown < 330<<20 {
		t.Fatalf("the cache disk grew %d MiB for about 350 MiB written", grown>>20)
	}
	if err := e.save(t.Context(), key); err != nil {
		t.Fatal(err)
	}
	if err := e.restore(t.Context(), key); err != nil {
		t.Fatal(err)
	}

	// Without bun's 64 MiB the session is under this target already.
	if err := e.trimCache(t.Context(), key, 320<<20); err != nil {
		t.Fatal(err)
	}
	if out := run(key, "ls go-build/ab go-build/cd | grep -c -e warm -e big; ls go-build/cd | grep -c small"); out != "5\n2000\n" {
		t.Errorf("after a trim to 320 MiB the cache holds %q warm and large, then small entries; want one large entry gone", out)
	}
	if err := e.trimCache(t.Context(), key, 0); err != nil {
		t.Fatal(err)
	}
	if out := run(key, "ls go-build/ab go-build/cd bun | grep -v :"); strings.Join(strings.Fields(out), " ") != "pkg warm1-d warm2-d new-a" {
		t.Errorf("after a trim to nothing the cache holds %q, want the inherited entries, the one in use and bun's file", out)
	}
	deadline := time.Now().Add(30 * time.Second)
	for held()-before > 96<<20 {
		if time.Now().After(deadline) {
			t.Fatalf("after the trim the cache disk takes %d MiB more than before the fill, want about bun's 64", (held()-before)>>20)
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("the cache disk grew %d MiB and holds %d MiB more than before the fill after the trim", grown>>20, (held()-before)>>20)
}
