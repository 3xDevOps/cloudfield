package scheduler

import (
	"context"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/disk"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// budgetDiskRuntime measures VM disks and takes disk budgets, which its
// guests may ignore.
type budgetDiskRuntime struct{ *diskRuntime }

func (budgetDiskRuntime) SetDiskBudget(context.Context, runtime.ID, int64, int64) error { return nil }

// overrunEnv is an Enhanced env of VMs under a 10 GiB disk limit on a host
// with room, and two sessions whose sizes the test sets.
func overrunEnv(t *testing.T) (e *testEnv, dr *diskRuntime, set func(domain.RunID, int64), a, b domain.RunID) {
	t.Helper()
	e, _ = newACPEnv(t, func(cfg *Config) {
		dr = &diskRuntime{acpRuntime: cfg.Runtime.(*acpRuntime), use: map[runtime.ID]int64{}, held: map[runtime.ID]bool{}}
		cfg.Runtime = budgetDiskRuntime{dr}
		cfg.MinFreeBytes, cfg.RunDiskBytes = 10<<30, 10*gib
		cfg.filesystemCapacity = func(string) (disk.Usage, error) {
			return disk.Usage{TotalBytes: 100 << 30, FreeBytes: 50 << 30}, nil
		}
	})
	a, b = e.launchACP(t, "say pong").ID, e.launchACP(t, "say pong").ID
	for _, run := range []domain.RunID{a, b} {
		waitItems(t, e.sched, run, "the turn", turnEnded("end_turn", 1))
		// The turn log precedes the idle report that writes the session reason.
		e.waitStoreStatus(t, run, domain.RunNeedsAttention)
	}
	set = func(run domain.RunID, n int64) {
		cid := e.cid(t, run)
		dr.mu.Lock()
		dr.use[cid] = n
		dr.mu.Unlock()
	}
	return e, dr, set, a, b
}

func (dr *diskRuntime) holds(id runtime.ID) bool {
	dr.mu.Lock()
	defer dr.mu.Unlock()
	return dr.held[id]
}

// overrunPaused waits for the note of run's pause past its disk limit.
func overrunPaused(t *testing.T, sub events.Subscription, run domain.RunID) string {
	t.Helper()
	for {
		if msg := waitTimelineEvent(t, sub, run, events.TimelineNote).Payload.(events.TimelinePayload).Message; strings.HasPrefix(msg, "Paused this session: ") {
			return msg
		}
	}
}

// A VM sandbox measured far past its bound and still growing, whose guest
// let its writes through, is paused and its VM stopped, and put before its
// owner; one under the margin, or past it and not growing, such as one with
// an allowance for a large kept checkout, is not.
func TestTheGuardPausesASandboxFarPastItsLimitWhileItGrows(t *testing.T) {
	t.Parallel()
	e, dr, set, a, b := overrunEnv(t)
	sub := e.subscribe(t)
	ctx := t.Context()
	set(a, 5*gib)
	set(b, 20*gib)
	e.sched.guardVMDisks(ctx)
	for _, size := range []int64{13*gib + 900<<20, 14*gib - 20<<20} {
		set(a, size)
		set(b, 24*gib)
		e.sched.guardVMDisks(ctx)
	}
	if e.sched.Paused(a) || e.sched.Paused(b) {
		t.Fatalf("paused %v and %v under their margins; want neither", e.sched.Paused(a), e.sched.Paused(b))
	}
	set(a, 14*gib+16<<20)
	e.sched.guardVMDisks(ctx)
	if e.sched.Paused(a) {
		t.Fatal("paused a sandbox that grew less than 64 MiB past its margin")
	}
	set(a, 14*gib+100<<20)
	e.sched.guardVMDisks(ctx)
	if !e.sched.Paused(a) || !dr.holds(e.cid(t, a)) || e.sched.Paused(b) {
		t.Fatalf("paused %v, VM stopped %v, the other paused %v; want the growing one alone paused and stopped", e.sched.Paused(a), dr.holds(e.cid(t, a)), e.sched.Paused(b))
	}
	want := "Paused this session: its sandbox holds 14.1 GB, past its 10.0 GB disk limit by more than 4.0 GB, and was still growing. Writes should have failed at the limit, so something in the sandbox ignores it. Nothing was removed. Resume the session and delete files to bring it under the limit."
	if note := overrunPaused(t, sub, a); note != want {
		t.Fatalf("note = %q, want %q", note, want)
	}
	if row, err := e.db.GetRun(ctx, a); err != nil || row.Status != domain.RunNeedsAttention || row.Activity != domain.ActivityNeedsYou ||
		row.Reason != "disk limit: paused at 14.1 GB, more than 4.0 GB past its 10.0 GB limit and still growing; resume it and delete files" {
		t.Fatalf("row %+v, %v; want it before its owner with the reason", row, err)
	}
	set(b, 25*gib)
	e.sched.guardVMDisks(ctx)
	if e.sched.Paused(b) {
		t.Fatal("paused a sandbox past its allowance by less than its margin")
	}
}

// A person's Resume lets a paused sandbox run and takes it off the reason;
// only growth past where it then stands pauses it again, also across a
// server restart, and its end still saves its work.
func TestAResumedOverrunIsPausedAgainOnlyIfItGrows(t *testing.T) {
	t.Parallel()
	e, _, set, a, _ := overrunEnv(t)
	ctx := t.Context()
	set(a, 5*gib)
	e.sched.guardVMDisks(ctx)
	set(a, 14*gib+100<<20)
	e.sched.guardVMDisks(ctx)
	if !e.sched.Paused(a) {
		t.Fatal("the growing sandbox was not paused")
	}
	if err := e.sched.Resume(ctx, a, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if row, err := e.db.GetRun(ctx, a); err != nil || e.sched.Paused(a) || strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix) {
		t.Fatalf("after Resume paused %v, row %+v, %v; want it running and off the reason", e.sched.Paused(a), row, err)
	}
	e.sched.guardVMDisks(ctx)
	if e.sched.Paused(a) {
		t.Fatal("a resumed sandbox that did not grow was paused again")
	}
	set(a, 14*gib+200<<20)
	e.sched.guardVMDisks(ctx)
	if !e.sched.Paused(a) {
		t.Fatal("a resumed sandbox that grew again was not paused")
	}

	e.sched = e.restartACP(t)
	e.sched.guardVMDisks(ctx)
	if row, err := e.db.GetRun(ctx, a); err != nil || !e.sched.Paused(a) || !strings.HasPrefix(row.Reason, domain.DiskLimitReasonPrefix) {
		t.Fatalf("after a restart paused %v, row %+v, %v; want it still paused with its reason", e.sched.Paused(a), row, err)
	}
	if err := e.sched.CloseRun(ctx, a, e.member.ID, domain.RunMerged); err != nil {
		t.Fatal(err)
	}
	e.waitEnded(t, a)
	if commits := e.git.commitsFor(a); len(commits) == 0 {
		t.Fatal("the end of the paused session committed nothing")
	}
}
