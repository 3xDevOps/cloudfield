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
