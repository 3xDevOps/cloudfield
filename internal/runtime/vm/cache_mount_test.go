package vm

import (
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/guest"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/vmkind"
)

func cacheRunMount(hostPath string) runtime.Mount {
	return runtime.Mount{HostPath: hostPath, ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
}

// setCacheMount overwrites the record's cache mount with the one it is given,
// keeping the overlay the scheduler rebuilds for an isolated run, and adds a run
// cache mount to a record that has none, as a migrated record does.
func TestSetCacheMountSetsTheCacheMount(t *testing.T) {
	h := newHarness(t)
	home := runtime.Mount{HostPath: "/data/homes/m1", ContainerPath: "/root"}
	cache := runtime.Mount{HostPath: "/data/cache/m1/runs", ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache, Overlay: "/overlay/run-x/cache"}
	spec := sessionSpec("run-x")
	spec.Mounts = []runtime.Mount{home, cache}
	if _, err := h.engine.create(t.Context(), spec.CreationKey, spec, options{Kind: vmkind.Session}); err != nil {
		t.Fatalf("create: %v", err)
	}

	want := runtime.Mount{HostPath: "/data/cache/m2/runs", ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache, Overlay: cache.Overlay}
	if err := h.engine.setCacheMount("run-x", want); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-x")
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := cacheMount(rec.Mounts); !ok || m != want {
		t.Fatalf("cache mount = %+v, present %v; want %+v", m, ok, want)
	}
	if rec.Mounts[0] != home {
		t.Errorf("a non-cache mount changed: %+v, want %+v", rec.Mounts[0], home)
	}

	// The same mount rewrites nothing and still succeeds.
	if err = h.engine.setCacheMount("run-x", want); err != nil {
		t.Fatal(err)
	}

	// A record that carries no cache mount, as a migrated record, gains the
	// mount it is given.
	plain := sessionSpec("run-y")
	plain.Mounts = []runtime.Mount{home}
	if _, err = h.engine.create(t.Context(), plain.CreationKey, plain, options{Kind: vmkind.Session}); err != nil {
		t.Fatalf("create: %v", err)
	}
	added := cacheRunMount("/data/cache/m3/runs")
	if err = h.engine.setCacheMount("run-y", added); err != nil {
		t.Fatal(err)
	}
	rec, err = h.engine.load("run-y")
	if err != nil {
		t.Fatal(err)
	}
	if m, ok := cacheMount(rec.Mounts); !ok || m != added {
		t.Errorf("a record with no cache mount gained %+v, want %+v", m, added)
	}
	if rec.Mounts[0] != home {
		t.Errorf("adding a cache mount changed a non-cache mount: %+v", rec.Mounts[0])
	}
}

// After the mount is set, a cold boot builds its cache disk over the new pool
// and a stop that grew the cache promotes to it, not to the pool the record
// named when the VM was created.
func TestABootAfterSetCacheMountUsesTheNewPool(t *testing.T) {
	h := newHarness(t)
	h.images.promoted = make(chan string, 4)
	cache := runtime.Mount{HostPath: "/data/cache/m1/runs", ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache}
	const newPath = "/data/cache/m2/runs"
	seed, grown := guest.CacheUse{FreeBlocks: 900, FreeInodes: 90}, guest.CacheUse{FreeBlocks: 800, FreeInodes: 90}
	count := func(use guest.CacheUse) {
		g := h.guest("run-x")
		g.mu.Lock()
		g.cacheUse = use
		g.mu.Unlock()
	}

	spec := sessionSpec("run-x")
	spec.Mounts = []runtime.Mount{cache}
	count(seed)
	h.createStarted("run-x", spec)
	if err := h.engine.stop(t.Context(), "run-x", time.Second); err != nil {
		t.Fatal(err)
	}

	if err := h.engine.setCacheMount("run-x", cacheRunMount(newPath)); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.start(t.Context(), "run-x"); err != nil {
		t.Fatal(err)
	}
	wantPool := cachePool(runtime.Mount{HostPath: newPath})
	if got := h.images.lastCachePool(); got != wantPool {
		t.Errorf("cold boot rebuilt the cache disk over pool %q, want the member pool %q", got, wantPool)
	}
	if storedPool := cachePool(cache); h.images.lastCachePool() == storedPool {
		t.Errorf("cold boot rebuilt over the stored pool %q, not the member pool", storedPool)
	}
	count(grown)
	if err := h.engine.stop(t.Context(), "run-x", time.Second); err != nil {
		t.Fatal(err)
	}
	h.engine.promotions.Wait()
	select {
	case got := <-h.images.promoted:
		if want := cachePool(runtime.Mount{HostPath: newPath}) + " cache.img.snapshot"; got != want {
			t.Errorf("promoted %q, want %q over the new pool", got, want)
		}
	default:
		t.Error("a grown cache was not promoted after the mount was set")
	}
}

// An isolated run's re-supplied cache mount carries an overlay, so a stop does
// not promote its cache to the member's pool.
func TestAnIsolatedResuppliedCacheIsNotPromoted(t *testing.T) {
	h := newHarness(t)
	h.images.promoted = make(chan string, 2)
	seed, grown := guest.CacheUse{FreeBlocks: 900, FreeInodes: 90}, guest.CacheUse{FreeBlocks: 800, FreeInodes: 90}
	count := func(use guest.CacheUse) {
		g := h.guest("run-x")
		g.mu.Lock()
		g.cacheUse = use
		g.mu.Unlock()
	}

	// A migrated record carries no cache mount.
	h.createStarted("run-x", sessionSpec("run-x"))
	if err := h.engine.stop(t.Context(), "run-x", time.Second); err != nil {
		t.Fatal(err)
	}

	// The member re-supplies an isolated run's mount, with its overlay.
	iso := runtime.Mount{HostPath: "/data/cache/member/runs", ContainerPath: "/cloudfield-cache", Kind: runtime.MountCache, Overlay: "/overlay/run-x/cache"}
	if err := h.engine.setCacheMount("run-x", iso); err != nil {
		t.Fatal(err)
	}
	count(seed)
	if err := h.engine.start(t.Context(), "run-x"); err != nil {
		t.Fatal(err)
	}
	count(grown)
	if err := h.engine.stop(t.Context(), "run-x", time.Second); err != nil {
		t.Fatal(err)
	}
	h.engine.promotions.Wait()
	if n := len(h.images.promoted); n != 0 {
		t.Errorf("an isolated session's cache was promoted %d times despite its overlay", n)
	}
}
