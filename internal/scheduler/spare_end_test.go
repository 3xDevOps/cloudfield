package scheduler

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// silentSpareRuntime's halted VMs answer nothing, as a guest whose vCPUs
// are stopped does once its monitor stops answering too: an unhalt fails,
// and a graceful stop waits for its caller to give up.
type silentSpareRuntime struct {
	*spareRuntime
	ended atomic.Int32
	// answers lets an unhalt through, for the claims a test makes.
	answers atomic.Bool
}

func (r *silentSpareRuntime) Unhalt(ctx context.Context, id runtime.ID) error {
	if r.answers.Load() {
		return r.spareRuntime.Unhalt(ctx, id)
	}
	return errors.New("unhalt: the monitor does not answer")
}

func (r *silentSpareRuntime) Stop(ctx context.Context, id runtime.ID, grace time.Duration) error {
	if c, err := r.get(id); err == nil && containerState(c) == "paused" {
		<-ctx.Done()
		return fmt.Errorf("stop: the guest does not answer: %w", ctx.Err())
	}
	return r.spareRuntime.Stop(ctx, id, grace)
}

func (r *silentSpareRuntime) StartExecPipe(ctx context.Context, id runtime.ID, spec runtime.ExecSpec) (runtime.ManagedExec, error) {
	exec, err := r.spareRuntime.StartExecPipe(ctx, id, spec)
	if err != nil {
		return nil, err
	}
	return silentExec{ManagedExec: exec, rt: r, id: id}, nil
}

// silentExec is a command in a silentSpareRuntime VM, whose stop waits for
// its caller to give up while the VM is halted.
type silentExec struct {
	runtime.ManagedExec
	rt *silentSpareRuntime
	id runtime.ID
}

func (x silentExec) Stop(ctx context.Context, grace time.Duration) (runtime.ExitStatus, error) {
	if !x.rt.answers.Load() && x.rt.Halted(ctx, x.id) {
		<-ctx.Done()
		return runtime.ExitStatus{}, fmt.Errorf("stop: the guest does not answer: %w", ctx.Err())
	}
	return x.ManagedExec.Stop(ctx, grace)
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

// silentPool gives the member a burst's three halted spares in VMs that
// answer nothing from here on. The claim that made the burst ended no VM.
func silentPool(t *testing.T) (*testEnv, *silentSpareRuntime, []domain.RunID) {
	t.Helper()
	var rt *silentSpareRuntime
	e, _ := newSpareEnv(t, withSparePool, func(cfg *Config) {
		rt = &silentSpareRuntime{spareRuntime: cfg.Runtime.(*spareRuntime)}
		cfg.Runtime = rt
	})
	rt.answers.Store(true)
	pool := burstPool(t, e)
	rt.answers.Store(false)
	if got := rt.ended.Load(); got != 0 {
		t.Fatalf("%d VMs were ended while a launch claimed a spare, want none", got)
	}
	return e, rt, pool
}

// The sweep that removes a kind's spare past its depth asks nothing of that
// spare's guest and leaves the others halted. A spare a launch then claims
// holds a person's work: its kill stops it through its guest.
func TestThePoolsSweepEndsASpareAndNeverAClaimedOne(t *testing.T) {
	t.Parallel()
	e, rt, pool := silentPool(t)
	cid := e.cid(t, pool[0])
	e.sched.mu.Lock()
	for _, slot := range e.sched.members[e.member.ID].slots {
		slot.burst = slot.burst.Add(-spareBurstLife)
	}
	e.sched.mu.Unlock()
	e.sched.sweepSpares()
	waitFor(t, "the spare past its kind's depth to go", func() bool {
		e.sched.mu.Lock()
		_, live := e.sched.runs[pool[0]]
		e.sched.mu.Unlock()
		_, err := rt.get(cid)
		return !live && errors.Is(err, runtime.ErrNotFound)
	})
	if got, kept := rt.ended.Load(), e.spares(t); got != 1 || !slices.Equal(kept, pool[1:]) {
		t.Fatalf("the sweep ended %d VMs and left %q, want one ended and %q left", got, kept, pool[1:])
	}
	e.nothingPublished(t, pool[0])

	rt.answers.Store(true)
	claimed := e.launchClaude(t, "say pong once more", domain.LaunchOptions{})
	if claimed.ID != pool[1] {
		t.Fatalf("the launch is %s, want the spare %s", claimed.ID, pool[1])
	}
	e.opened(t, claimed.ID)
	if err := e.sched.Kill(t.Context(), claimed.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	if got := rt.ended.Load(); got != 1 {
		t.Fatalf("%d VMs were ended after the kill of a session that was a spare, want only the swept spare's", got)
	}
}

// The next server keeps two of a kind's three halted spares and removes the
// third, which it has not run again, without a word from its guest.
func TestARestartEndsTheSpareItsPoolHasNoRoomFor(t *testing.T) {
	t.Parallel()
	e, rt, pool := silentPool(t)
	cid := e.cid(t, pool[0])
	e.sched = e.restartACP(t)
	waitFor(t, "the VM of the spare the next server does not keep to go", func() bool {
		_, err := rt.get(cid)
		return errors.Is(err, runtime.ErrNotFound)
	})
	if got, kept := rt.ended.Load(), e.spares(t); got != 1 || !slices.Equal(kept, pool[1:]) {
		t.Fatalf("the restart ended %d VMs and left %q, want one ended and %q left", got, kept, pool[1:])
	}
	for _, run := range pool[1:] {
		if !rt.Halted(t.Context(), e.cid(t, run)) {
			t.Fatalf("the kept spare %s is not halted", run)
		}
	}
}
