package vm

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/guest"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// setCachePath replaces the host path of the record's cache mount, keeping its
// overlay, kind and target, and adds a run cache mount to a record that has
// none, as a migrated record does.
func TestSetCachePathSetsTheCacheMountHostPath(t *testing.T) {
	h := newHarness(t)
	home := runtime.Mount{HostPath: "/data/homes/m1", ContainerPath: "/root"}
	cache := runtime.Mount{HostPath: "/data/cache/m1/runs", ContainerPath: "/aether-cache", Kind: runtime.MountCache, Overlay: "/overlay/run-x/cache"}
	spec := sessionSpec("run-x")
	spec.Mounts = []runtime.Mount{home, cache}
	if _, err := h.engine.create(t.Context(), spec.CreationKey, spec, options{}); err != nil {
		t.Fatalf("create: %v", err)
	}

	const newPath = "/data/cache/m2/runs"
	if err := h.engine.setCachePath("run-x", newPath); err != nil {
		t.Fatal(err)
	}
	rec, err := h.engine.load("run-x")
	if err != nil {
		t.Fatal(err)
	}
	m, ok := cacheMount(rec.Mounts)
	if !ok || m.HostPath != newPath {
		t.Fatalf("cache mount = %+v, present %v; want host path %q", m, ok, newPath)
	}
	if m.Overlay != cache.Overlay || m.Kind != runtime.MountCache || m.ContainerPath != cache.ContainerPath {
		t.Errorf("cache mount lost its overlay, kind or target: %+v", m)
	}
	if rec.Mounts[0] != home {
		t.Errorf("a non-cache mount changed: %+v, want %+v", rec.Mounts[0], home)
	}

	// The same host path rewrites nothing and still succeeds.
	if err := h.engine.setCachePath("run-x", newPath); err != nil {
		t.Fatal(err)
	}

	// A record that carries no cache mount, as a migrated record, gains a run
	// cache mount over the given pool.
	plain := sessionSpec("run-y")
	plain.Mounts = []runtime.Mount{home}
	if _, err := h.engine.create(t.Context(), plain.CreationKey, plain, options{}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := h.engine.setCachePath("run-y", newPath); err != nil {
		t.Fatal(err)
	}
	rec, err = h.engine.load("run-y")
	if err != nil {
		t.Fatal(err)
	}
	added, ok := cacheMount(rec.Mounts)
	if !ok || added.HostPath != newPath || added.ContainerPath != "/aether-cache" || added.Kind != runtime.MountCache {
		t.Errorf("a record with no cache mount gained %+v, want a run cache mount over %q", added, newPath)
	}
	if rec.Mounts[0] != home {
		t.Errorf("adding a cache mount changed a non-cache mount: %+v", rec.Mounts[0])
	}
}

// After the host path is replaced, a cold boot builds its cache disk over the
// new pool and a stop that grew the cache promotes to it, not to the pool the
// record named when the VM was created.
func TestABootAfterSetCachePathUsesTheNewPool(t *testing.T) {
	h := newHarness(t)
	h.images.promoted = make(chan string, 4)
	cache := runtime.Mount{HostPath: "/data/cache/m1/runs", ContainerPath: "/aether-cache", Kind: runtime.MountCache}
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

	if err := h.engine.setCachePath("run-x", newPath); err != nil {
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
		t.Error("a grown cache was not promoted after the host path changed")
	}
}
