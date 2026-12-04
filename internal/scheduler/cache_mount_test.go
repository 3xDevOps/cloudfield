package scheduler

import (
	"context"
	"path/filepath"
	"sync"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memberhome"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

type cachePathRuntime struct {
	runtime.Runtime
	mu    sync.Mutex
	calls []cachePathCall
}

type cachePathCall struct {
	id       runtime.ID
	hostPath string
}

func (r *cachePathRuntime) PublishCache(context.Context, runtime.ID) error { return nil }

func (r *cachePathRuntime) SetCachePath(_ context.Context, id runtime.ID, hostPath string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, cachePathCall{id, hostPath})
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

// resupplyCacheMount hands the runtime the run pool derived from the session's
// member, regardless of the path the record stored at creation.
func TestResupplyCacheMountDerivesTheMemberPool(t *testing.T) {
	t.Parallel()
	homes := newCacheHomes(t)
	rt := &cachePathRuntime{}
	s := &Scheduler{cfg: Config{Homes: homes, Runtime: rt}}
	member := domain.MemberID("member")

	if err := s.resupplyCacheMount(context.Background(), member, "vm-run-x"); err != nil {
		t.Fatalf("resupplyCacheMount: %v", err)
	}
	want := filepath.Join(homes.CacheRoot(), string(member), "runs", "data")
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.calls) != 1 || rt.calls[0].id != "vm-run-x" || rt.calls[0].hostPath != want {
		t.Fatalf("SetCachePath calls = %+v, want one for vm-run-x with host path %q", rt.calls, want)
	}
}

// With no cache seam, no home store or no member, the resume sets no mount.
func TestResupplyCacheMountSkipsWhenItCannotDeriveAPool(t *testing.T) {
	t.Parallel()
	homes := newCacheHomes(t)
	rt := &cachePathRuntime{}

	noHomes := &Scheduler{cfg: Config{Runtime: rt}}
	if err := noHomes.resupplyCacheMount(context.Background(), "member", "vm-run-x"); err != nil {
		t.Fatal(err)
	}
	emptyMember := &Scheduler{cfg: Config{Homes: homes, Runtime: rt}}
	if err := emptyMember.resupplyCacheMount(context.Background(), "", "vm-run-x"); err != nil {
		t.Fatal(err)
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if len(rt.calls) != 0 {
		t.Fatalf("SetCachePath was called %d times, want none", len(rt.calls))
	}
}
