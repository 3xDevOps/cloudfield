package vm

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmimage"
)

// A stopped VM holds no cache disk and no link to the cache it was made
// over, and takes a disk over the member's newest cache when it starts
// again. A saved VM, whose memory holds the disk's filesystem, keeps its
// own. A server start removes the cache disks an earlier server left with
// stopped VMs, and promotes none of them.
func TestAStoppedVMKeepsNoCacheDisk(t *testing.T) {
	h := newHarness(t)
	cache := runtime.Mount{HostPath: "/data/cache/m1/runs", ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	session := func(key string) {
		spec := sessionSpec(key)
		spec.Mounts = []runtime.Mount{cache}
		h.createStarted(key, spec)
	}
	held := func(key string) []string {
		files, err := filepath.Glob(h.engine.path(key, cacheDisk+"*"))
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	made := func() int {
		h.images.mu.Lock()
		defer h.images.mu.Unlock()
		return h.images.cacheDisks
	}

	session("run-a")
	if err := h.engine.save(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if got := held("run-a"); len(got) != 2 {
		t.Fatalf("a saved VM holds %v, want its cache disk and the link to its base", got)
	}
	if err := h.engine.restore(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.stop(t.Context(), "run-a", time.Second); err != nil {
		t.Fatal(err)
	}
	if got := held("run-a"); len(got) != 0 {
		t.Errorf("a stopped VM still holds %v", got)
	}
	if rec, err := h.engine.load("run-a"); err != nil || rec.Cache.Path != "" {
		t.Errorf("a stopped VM's record names cache disk %+v, %v", rec.Cache, err)
	}
	if err := h.engine.start(t.Context(), "run-a"); err != nil {
		t.Fatal(err)
	}
	if args := strings.Join(h.units.last().launch.Args, " "); made() != 2 || len(held("run-a")) != 2 || !strings.Contains(args, "cache.img,image_type=qcow2,backing_files=on,id=cache,serial=cache") {
		t.Errorf("a VM started again had %d cache disks made, holds %v and launches with:\n%s\nwant a second cache disk, attached", made(), held("run-a"), args)
	}

	// A guest the stop had to kill promotes nothing, and stopped all the same.
	session("run-k")
	h.guest("run-k").unresponsive = true
	if err := h.engine.stop(t.Context(), "run-k", time.Second); err != nil {
		t.Fatal(err)
	}
	if got := held("run-k"); len(got) != 0 {
		t.Errorf("a VM its stop had to kill still holds %v", got)
	}

	// What an earlier server left: run-old stopped with its cache disk,
	// still to promote after a promotion that failed, run-cut stopped with
	// the removal recorded but not done, run-saved saved.
	for _, key := range []string{"run-old", "run-cut"} {
		session(key)
		rec, err := h.engine.load(key)
		if err != nil {
			t.Fatal(err)
		}
		disk := rec.Cache
		if err = h.engine.stop(t.Context(), key, time.Second); err != nil {
			t.Fatal(err)
		}
		if _, err = h.images.NewCacheDisk(t.Context(), "", disk.Path); err != nil {
			t.Fatal(err)
		}
		if key == "run-cut" {
			continue
		}
		if rec, err = h.engine.load(key); err != nil {
			t.Fatal(err)
		}
		rec.Cache, rec.CacheRan = disk, true
		if !rec.CacheSynced {
			t.Fatal("a clean stop left the cache unsynced")
		}
		if err = h.engine.store(rec); err != nil {
			t.Fatal(err)
		}
	}
	session("run-saved")
	if err := h.engine.save(t.Context(), "run-saved"); err != nil {
		t.Fatal(err)
	}
	h.engine.promotions.Wait()
	h.images.mu.Lock()
	h.images.promoted = make(chan string, 1)
	h.images.mu.Unlock()
	next := h.newEngine(filepath.Dir(h.engine.root))
	next.settle(t.Context())
	next.promotions.Wait()
	select {
	case got := <-h.images.promoted:
		t.Errorf("a server start promoted %q", got)
	default:
	}
	for _, key := range []string{"run-old", "run-cut"} {
		if rec, err := next.load(key); err != nil || rec.Cache.Path != "" || len(held(key)) != 0 {
			t.Errorf("after a server start, stopped %s has cache disk %+v, %v and holds %v", key, rec.Cache, err, held(key))
		}
	}
	for _, key := range []string{"run-saved", "run-a"} {
		if got := held(key); len(got) != 2 {
			t.Errorf("after a server start, %s, which did not stop, holds %v; want its cache disk and the link to its base", key, got)
		}
	}
	if err := next.restore(t.Context(), "run-saved"); err != nil {
		t.Errorf("restore a saved VM after a server start: %v", err)
	}
}

// A boot tells the guest when the cache under its disk was taken.
func TestABootTellsTheGuestWhichCacheFilesAreInherited(t *testing.T) {
	h := newHarness(t)
	h.createStarted("run-a", sessionSpec("run-a"))
	rec, err := h.engine.load("run-a")
	if err != nil {
		t.Fatal(err)
	}
	rec.Cache = vmimage.Disk{Path: "cache.img", Format: vmimage.FormatQcow2, Backing: vmimage.RootPin("/vms/run-a/cache.img", "cache:01767225600999999999-ab12")}
	l, err := h.engine.bootLaunch(t.Context(), rec)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := guest.ParseCmdline(l.Args[slices.Index(l.Args, "--cmdline")+1])
	if err != nil || cfg.CacheSince != 1767225600 {
		t.Errorf("the guest is told its inherited cache files are older than %d, %v; want 1767225600", cfg.CacheSince, err)
	}
}

// A stop promotes a cache only when the guest counts other than it did
// before the first boot on the disk, also when the VM was saved in between.
// A guest that gives no count promotes as one whose cache grew.
func TestAVMThatAddedNothingPromotesNoCache(t *testing.T) {
	h := newHarness(t)
	cache := runtime.Mount{HostPath: "/data/cache/m1/runs", ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	h.images.promoted = make(chan string, 8)
	seed, grown := guest.CacheUse{FreeBlocks: 900, FreeInodes: 90}, guest.CacheUse{FreeBlocks: 800, FreeInodes: 90}
	count := func(key string, use guest.CacheUse, err error) {
		g := h.guest(key)
		g.mu.Lock()
		g.cacheUse, g.cacheUseErr = use, err
		g.mu.Unlock()
	}
	session := func(key string) {
		count(key, seed, nil)
		spec := sessionSpec(key)
		spec.Mounts = []runtime.Mount{cache}
		h.createStarted(key, spec)
	}
	stopped := func(key string) int {
		t.Helper()
		if err := h.engine.stop(t.Context(), key, time.Second); err != nil {
			t.Fatal(err)
		}
		h.engine.promotions.Wait()
		n := len(h.images.promoted)
		for range n {
			<-h.images.promoted
		}
		return n
	}

	session("run-idle")
	if n := stopped("run-idle"); n != 0 {
		t.Errorf("a session that added nothing to its cache promoted it %d times", n)
	}
	if got, _ := filepath.Glob(h.engine.path("run-idle", cacheDisk+"*")); len(got) != 0 {
		t.Errorf("a stopped VM that promoted nothing still holds %v", got)
	}
	// Started again it is on a new disk, which it counts anew.
	count("run-idle", grown, nil)
	if err := h.engine.start(t.Context(), "run-idle"); err != nil {
		t.Fatal(err)
	}
	if n := stopped("run-idle"); n != 0 {
		t.Errorf("a session started again on a new disk, which it left as it found, promoted it %d times", n)
	}

	session("run-grew")
	count("run-grew", grown, nil)
	if n := stopped("run-grew"); n != 1 {
		t.Errorf("a session that added to its cache promoted it %d times, want once", n)
	}

	session("run-saved")
	count("run-saved", grown, nil)
	if err := h.engine.save(t.Context(), "run-saved"); err != nil {
		t.Fatal(err)
	}
	if n := stopped("run-saved"); n != 1 {
		t.Errorf("a session saved after it added to its cache, then stopped, promoted it %d times, want once", n)
	}

	session("run-mute")
	count("run-mute", guest.CacheUse{}, errors.New("unimplemented"))
	if n := stopped("run-mute"); n != 1 {
		t.Errorf("a session whose guest gives no count promoted its cache %d times, want once", n)
	}
}

// A spare session's VM never publishes its cache disk, however it stops for
// good: no member has used it. Once a launch claims the session, the flag is
// lifted and the cache is published as any session's.
func TestAnUnpublishedCacheIsPromotedOnlyOncePublished(t *testing.T) {
	h := newHarness(t)
	h.images.promoted = make(chan string, 4)
	cache := runtime.Mount{HostPath: "/data/cache/m1/runs", ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	promoted := func() string {
		h.engine.promotions.Wait()
		select {
		case got := <-h.images.promoted:
			return got
		default:
			return ""
		}
	}
	spare := func(key string) {
		spec := sessionSpec(key)
		spec.Mounts, spec.CacheUnpublished = []runtime.Mount{cache}, true
		h.createStarted(key, spec)
	}

	spare("run-stopped")
	if err := h.engine.stop(t.Context(), "run-stopped", time.Second); err != nil {
		t.Fatal(err)
	}
	if got := promoted(); got != "" {
		t.Errorf("a stopped spare promoted %q", got)
	}

	spare("run-saved")
	if err := h.engine.save(t.Context(), "run-saved"); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.destroy(t.Context(), "run-saved"); err != nil {
		t.Fatal(err)
	}
	if got := promoted(); got != "" {
		t.Errorf("a saved spare that was deleted promoted %q", got)
	}

	h.createWithCheckoutDisk("run-lingering", cache)
	rec, err := h.engine.load("run-lingering")
	if err != nil {
		t.Fatal(err)
	}
	rec.CacheUnpublished = true
	if err = h.engine.store(rec); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.stop(t.Context(), "run-lingering", time.Second); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.destroy(t.Context(), "run-lingering"); err != nil {
		t.Fatal(err)
	}
	if got := promoted(); got != "" {
		t.Errorf("a lingering spare that was deleted promoted %q", got)
	}

	spare("run-claimed")
	if err = h.engine.publishCache("run-claimed"); err != nil {
		t.Fatal(err)
	}
	if err = h.engine.stop(t.Context(), "run-claimed", time.Second); err != nil {
		t.Fatal(err)
	}
	if got, want := promoted(), cachePool(cache)+" cache.img.snapshot"; got != want {
		t.Errorf("promoted %q once the cache was published, want %q", got, want)
	}
}
