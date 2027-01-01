//go:build kvm

package helper

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestKVMTrimCacheLeavesRoomToKeepTheDisk trims a disk over its target, has
// a session add what 3 GiB are to the real one before the next trim, and
// checks that the disk copied for the member's next session stays under the
// size vmimage keeps. Everything is a 16th of its real size.
func TestKVMTrimCacheLeavesRoomToKeepTheDisk(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root")
	}
	const (
		scale = 16
		size  = 32 << 30 / scale // vmimage's cacheSize
		limit = 20 << 30 / scale // vmimage's cacheLimit
		added = 3 << 30 / scale
		entry = 8 << 20
	)
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		out, err := exec.Command(args[0], args[1:]...).CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	img, mnt := filepath.Join(dir, "cache.img"), filepath.Join(dir, "mnt")
	run("truncate", "-s", fmt.Sprint(size), img)
	run("mkfs.ext4", "-q", "-F", "-E", "lazy_journal_init=1", img)
	if err := os.Mkdir(mnt, 0o755); err != nil {
		t.Fatal(err)
	}
	loop := run("losetup", "--find", "--show", img)
	t.Cleanup(func() { run("losetup", "--detach", loop) })
	run("mount", "-o", guestDiskOptions, loop, mnt)
	mounted := true
	t.Cleanup(func() {
		if mounted {
			run("umount", mnt)
		}
	})
	data := make([]byte, entry)
	fill := func(name string, bytes int, age time.Duration) {
		t.Helper()
		shard := filepath.Join(mnt, "go-build", "ab")
		if err := os.MkdirAll(shard, 0o755); err != nil {
			t.Fatal(err)
		}
		used := time.Now().Add(-age)
		for i := range bytes / entry {
			_, _ = rand.Read(data)
			p := filepath.Join(shard, fmt.Sprintf("%s%d-d", name, i))
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, used, used); err != nil {
				t.Fatal(err)
			}
		}
	}
	fill("inherited", 19<<30/scale, 5*time.Hour)
	run("sync", "-f", mnt)
	if err := trimCache(t.Context(), mnt, time.Now().Unix()+1, cacheOwnKeep/scale); err != nil {
		t.Fatal(err)
	}
	allocated := func(path string) int64 {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info.Sys().(*syscall.Stat_t).Blocks * 512
	}
	// ext4 can drop queued discards at unmount. Commit the deletions
	// and let the loop device reclaim space in the backing image first.
	run("sync", "-f", mnt)
	waitUntil(t, "the cache image to have room for the added entries", func() bool {
		return allocated(img) <= limit-added
	})
	fill("added", added, 0)
	run("umount", mnt)
	mounted = false
	run("cp", "--sparse=always", img, img+".kept")
	held := allocated(img + ".kept")
	t.Logf("the disk takes %d MiB of the %d MiB vmimage keeps", held>>20, limit>>20)
	if held > limit {
		t.Errorf("the disk takes %d MiB, over the %d MiB vmimage keeps", held>>20, limit>>20)
	}
}
