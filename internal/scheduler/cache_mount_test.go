package scheduler

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/memberhome"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

type cachePathRuntime struct {
	runtime.Runtime
	mu    sync.Mutex
	calls []cachePathCall
}

type cachePathCall struct {
	id    runtime.ID
	mount runtime.Mount
}

func (r *cachePathRuntime) PublishCache(context.Context, runtime.ID) error { return nil }

func (r *cachePathRuntime) SetCacheMount(_ context.Context, id runtime.ID, m runtime.Mount) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, cachePathCall{id, m})
	return nil
}

func newCacheHomes(t *testing.T) *memberhome.Manager {
	t.Helper()
	homes, err := memberhome.New(filepath.Join(t.TempDir(), "homes"), filepath.Join(t.TempDir(), "caches"), nil)
	if err != nil {
		t.Fatalf("memberhome.New: %v", err)
	}
	return homes
}

// resupplyCacheMount builds the run's cache mount from the session's member: a
// normal run gets the member pool with no overlay, and an isolated run keeps
// its cache overlay so a stop does not promote its cache to the pool.
func TestResupplyCacheMountBuildsTheMemberMount(t *testing.T) {
	t.Parallel()
	homes := newCacheHomes(t)
	rt := &cachePathRuntime{}
	s := &Scheduler{cfg: Config{Homes: homes, Runtime: rt, StateDir: t.TempDir()}}
	member := domain.MemberID("member")
	want := filepath.Join(homes.CacheRoot(), string(member), "runs", "data")

	s.resupplyCacheMount(context.Background(), &domain.Run{ID: "run-x", MemberID: member}, "vm-run-x")
	s.resupplyCacheMount(context.Background(), &domain.Run{ID: "run-y", MemberID: member, Permission: domain.PermissionIsolated}, "vm-run-y")

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.calls) != 2 {
		t.Fatalf("SetCacheMount calls = %+v, want one per run", rt.calls)
	}
	plain := rt.calls[0]
	if plain.id != "vm-run-x" || plain.mount.HostPath != want || plain.mount.ContainerPath != "/cloudfield-cache" || plain.mount.Kind != runtime.MountCache || plain.mount.Overlay != "" {
		t.Errorf("a normal run's mount = %+v, want the member pool %q with no overlay", plain.mount, want)
	}
	iso := rt.calls[1]
	if iso.id != "vm-run-y" || iso.mount.HostPath != want || iso.mount.Overlay == "" {
		t.Errorf("an isolated run's mount = %+v, want the member pool %q with an overlay", iso.mount, want)
	}
}

// With no cache seam, no home store or no run, the resume sets no mount.
func TestResupplyCacheMountSkipsWhenItCannotDeriveAPool(t *testing.T) {
	t.Parallel()
	homes := newCacheHomes(t)
	rt := &cachePathRuntime{}
	run := &domain.Run{ID: "run-x", MemberID: "member"}

	noHomes := &Scheduler{cfg: Config{Runtime: rt}}
	noHomes.resupplyCacheMount(context.Background(), run, "vm-run-x")
	emptyMember := &Scheduler{cfg: Config{Homes: homes, Runtime: rt}}
	emptyMember.resupplyCacheMount(context.Background(), &domain.Run{ID: "run-x"}, "vm-run-x")
	noRun := &Scheduler{cfg: Config{Homes: homes, Runtime: rt}}
	noRun.resupplyCacheMount(context.Background(), nil, "vm-run-x")

	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.calls) != 0 {
		t.Fatalf("SetCacheMount was called %d times, want none", len(rt.calls))
	}
}
