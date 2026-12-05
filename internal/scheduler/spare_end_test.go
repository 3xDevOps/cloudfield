package scheduler

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
)

// silentSpareRuntime's halted VMs answer nothing, as a guest whose vCPUs
// are stopped does once its monitor stops answering too: an unhalt fails,
// and a graceful stop waits for its caller to give up.
type silentSpareRuntime struct {
	*spareRuntime
	ended atomic.Int32
}

func (r *silentSpareRuntime) Unhalt(context.Context, runtime.ID) error {
	return errors.New("unhalt: the monitor does not answer")
}

func (r *silentSpareRuntime) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	if c, err := r.get(id); err == nil && containerState(c) == "paused" {
		<-ctx.Done()
		return fmt.Errorf("stop: the guest does not answer: %w", ctx.Err())
	}
	return r.spareRuntime.Stop(ctx, id, grace)
}

func (r *silentSpareRuntime) End(_ context.Context, id runtime.ID) error {
	c, err := r.get(id)
	if err != nil {
		return err
	}
	r.ended.Add(1)
	c.endProcess(137)
	return nil
}

// Nothing of a spare is kept, so its removal asks nothing of its guest: a
// halted spare whose guest cannot answer is gone at once, and is not waited
// for as a session that has work to commit would be.
func TestRemovingAHaltedSpareAsksNothingOfItsGuest(t *testing.T) {
	t.Parallel()
	var rt *silentSpareRuntime
	e, _ := newSpareEnv(t, func(cfg *Config) {
		rt = &silentSpareRuntime{spareRuntime: cfg.Runtime.(*spareRuntime)}
		cfg.Runtime = rt
	})
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	if cid := e.cid(t, spare); !rt.Halted(t.Context(), cid) {
		t.Fatal("the waiting spare's VM is not halted")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	began := time.Now()
	e.sched.DropSpares(ctx, e.member.ID, true)
	if err := ctx.Err(); err != nil {
		t.Fatalf("the spare whose guest does not answer was still there after %s: %v", time.Since(began).Round(time.Millisecond), err)
	}
	e.waitNoSpares(t)
	if got := rt.ended.Load(); got != 1 {
		t.Fatalf("the spare's VM was ended %d times, want once", got)
	}
	e.nothingPublished(t, spare)
}
