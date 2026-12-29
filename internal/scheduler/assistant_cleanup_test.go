package scheduler

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// slowDestroyRuntime holds every Destroy until its context ends and keeps
// each deadline it was given.
type slowDestroyRuntime struct {
	*fakeRuntime
	mu        *sync.Mutex
	deadlines *[]time.Time
}

func (r slowDestroyRuntime) Destroy(ctx context.Context, _ runtime.ID) error {
	d, _ := ctx.Deadline()
	r.mu.Lock()
	*r.deadlines = append(*r.deadlines, d)
	r.mu.Unlock()
	<-ctx.Done()
	return ctx.Err()
}

func TestAssistantCleanupEndsByTheCallersDeadline(t *testing.T) {
	t.Parallel()
	rt := newFakeRuntime()
	slow := slowDestroyRuntime{fakeRuntime: rt, mu: &sync.Mutex{}, deadlines: &[]time.Time{}}
	e := newTestEnv(t, func(c *Config) {
		c.Runtime = slow
		c.AssistantDir = assistantTempDir(t)
	})
	if _, err := rt.Create(t.Context(), runtime.Spec{Image: "busybox:1.36", Command: []string{"sleep", "infinity"}, CreationKey: assistantCreationKey(e.member.ID)}); err != nil {
		t.Fatal(err)
	}
	for name, cleanup := range map[string]func(context.Context) error{
		"destroy": func(ctx context.Context) error { return e.sched.destroyTerminalContainer(ctx, "c-made-up") },
		"stop":    func(ctx context.Context) error { return e.sched.StopAssistantContainers(ctx, e.member.ID) },
	} {
		slow.mu.Lock()
		*slow.deadlines = nil
		slow.mu.Unlock()
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		deadline, _ := ctx.Deadline()
		start := time.Now()
		err := cleanup(ctx)
		cancel()
		if took := time.Since(start); err == nil || took > 5*time.Second {
			t.Fatalf("%s: = %v after %v, want the caller's deadline to end it", name, err, took)
		}
		slow.mu.Lock()
		seen := append([]time.Time(nil), *slow.deadlines...)
		slow.mu.Unlock()
		if len(seen) == 0 {
			t.Fatalf("%s: nothing was destroyed", name)
		}
		for _, d := range seen {
			if d.After(deadline.Add(time.Second)) {
				t.Errorf("%s: a destroy ran to %v, past the caller's %v", name, d, deadline)
			}
		}
	}
}
