package scheduler

import (
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestAReplacementVMStartsAtItsLaunchSize(t *testing.T) {
	t.Parallel()
	for _, when := range []string{"wake with a missing VM", "resume with a kept VM"} {
		t.Run(when, func(t *testing.T) {
			e, sr, _ := sizeEnv(t, sleepsAtOnce, func(cfg *Config) { cfg.AwakeChanged = func(AwakeChange) {} })
			ctx := t.Context()
			cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
			run := e.runOf(t, cid)
			if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
				t.Fatalf("the ask = %+v, %v", got, err)
			}
			e.allowSize(t, run)
			if op := e.waitSizeOp(t, run); op.State != store.SizeOpDone {
				t.Fatalf("the operation ended as %+v", op)
			}
			switch when {
			case "resume with a kept VM":
				row, err := e.db.GetRun(ctx, run)
				if err != nil {
					t.Fatal(err)
				}
				leftByAnOlderServer(t, e, row)
				pty := newFakePTY()
				pty.logDir = e.pty.logDir
				e.sched = e.newScheduler(t, sr, pty)
				if err := e.sched.recoverRuns(ctx); err != nil {
					t.Fatal(err)
				}
				e.sched.recoverSizes(ctx)
				if _, err := e.sched.ResumeSession(ctx, run, e.member.ID, ResumeOptions{}); err != nil {
					t.Fatal(err)
				}
				waitAwake(t, e.sched, run)
			case "wake with a missing VM":
				e.sleepRun(t, run)
				if !sr.isSaved(cid) || e.sizeClaim(cid) != uint64(sr.HostMemory(4<<30)) {
					t.Fatal("the sleeping VM did not keep its saved state and size claim")
				}
				if err := sr.Destroy(ctx, cid); err != nil {
					t.Fatal(err)
				}
				if err := e.sched.WakeRun(ctx, run, e.member.ID); err != nil {
					t.Fatal(err)
				}
			}
			replacement := e.cid(t, run)
			if replacement == cid {
				t.Fatal("the original VM was not replaced")
			}
			if op, err := e.db.HeldSizeOp(ctx, run); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("size held after replacement = %+v, %v, want none", op, err)
			}
			if old, fresh := e.sizeClaim(cid), e.sizeClaim(replacement); old != 0 || fresh != 0 {
				t.Errorf("size claims after replacement = %d bytes for the lost VM and %d for its replacement, want neither", old, fresh)
			}
			e.sched.observeSizes(ctx)
			if got := e.sizeClock(t, run, launchSize, "mem-4"); got != launchSize {
				t.Errorf("the ledger counts the replacement at %q, want %q", got, launchSize)
			}
		})
	}
}
