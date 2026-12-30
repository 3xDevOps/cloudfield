package scheduler

import (
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestSizeChangeKeepsItsAwakeSession(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		failSet, failStart int64
		want               store.SizeOpState
		runningAt          int64
	}{
		"restart":         {want: store.SizeOpDone, runningAt: 4 << 30},
		"undo":            {failStart: 4 << 30, want: store.SizeOpUndone, runningAt: sizeBase},
		"undo also fails": {failSet: 4 << 30, failStart: sizeBase, want: store.SizeOpUndone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			e, sr, _ := sizeEnv(t, sleepsAtOnce)
			other := e.runOf(t, e.launchVM(t, sr.memoryRuntime, "other", 1<<30))
			e.sleepRun(t, other)
			cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
			run := e.runOf(t, cid)
			e.setAwake(t, domain.AwakeSettings{MaxAwakeSessions: 1})

			hold, err := e.sched.HoldRunAwake(ctx, run)
			if err != nil {
				t.Fatal(err)
			}
			err = e.sched.WakeRun(ctx, other, e.member.ID)
			hold()
			if !errors.Is(err, ErrAwakeLimit) {
				t.Fatalf("wake at the limit = %v, want it to wait", err)
			}
			g := &e.sched.awake
			g.mu.Lock()
			before, people := g.waiting[other], g.people
			g.mu.Unlock()

			sr.set(func() { sr.failSetTo, sr.failStartAt = tc.failSet, tc.failStart })
			if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
				t.Fatalf("the ask = %+v, %v", got, err)
			}
			e.allowSize(t, run)
			if op := e.waitSizeOp(t, run); op.State != tc.want {
				t.Fatalf("the operation ended as %+v, want %s", op, tc.want)
			}
			waitFor(t, "the size change to let go of the session", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				return e.sched.runs[run].resizing == nil
			})

			if tc.runningAt != 0 {
				if limit, err := sr.MemoryLimit(ctx, cid); err != nil || limit != tc.runningAt || containerState(e.container(t, run)) != "running" {
					t.Fatalf("limit %d, %v, want the VM running at %d", limit, err, tc.runningAt)
				}
				g.mu.Lock()
				after, turns := g.waiting[other], g.people
				g.mu.Unlock()
				if !before.wake || after != before || turns != people {
					t.Fatalf("queued wake %+v became %+v, starts for people changed from %d to %d", before, after, people, turns)
				}
				if got := e.awakeRuns(); len(got) != 1 || got[0] != run {
					t.Fatalf("awake sessions = %v, want only %s", got, run)
				}
				if err := e.sched.Pause(ctx, run, e.member.ID); err != nil {
					t.Fatal(err)
				}
			}
			waitAwake(t, e.sched, other)
			if got := e.awakeRuns(); len(got) != 1 || got[0] != other {
				t.Fatalf("awake sessions after release = %v, want only %s", got, other)
			}
		})
	}
}
