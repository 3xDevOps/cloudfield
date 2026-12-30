package scheduler

import (
	"context"
	"errors"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestRecoverSizeWithSavedVM(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		phase        store.SizeOpState
		attachFailed bool
		want         store.SizeOpState
	}{
		"old VM still up before the stop":  {store.SizeOpStopping, false, store.SizeOpDropped},
		"new VM started before reattach":   {store.SizeOpStarting, false, store.SizeOpDone},
		"failed reattach saved the new VM": {store.SizeOpReverting, true, store.SizeOpUndone},
		"old VM started during undo":       {store.SizeOpReverting, false, store.SizeOpUndone},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx := t.Context()
			e, sr, _ := sizeEnv(t, func(cfg *Config) {
				cfg.Store = &stopsBeforeStarting{Store: cfg.Store, reached: make(chan struct{}, 1)}
			})
			cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
			run := e.runOf(t, cid)
			if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
				t.Fatalf("the ask = %+v, %v", got, err)
			}
			e.allowSize(t, run)
			var entry *supervised
			waitFor(t, "the size change stopped its VM", func() bool {
				e.sched.mu.Lock()
				defer e.sched.mu.Unlock()
				entry = e.sched.runs[run]
				return entry != nil && !entry.asleepSince.IsZero() && entry.resizing == nil
			})
			op, err := e.db.OpenSizeOp(ctx, run)
			if err != nil || op.State != store.SizeOpStopping {
				t.Fatalf("at the stop: %+v, %v", op, err)
			}
			if tc.phase != store.SizeOpStopping {
				if _, err = e.db.AdvanceSizeOp(ctx, op.ID, store.SizeOpStopping, store.SizeOpStarting, "", e.sched.cfg.Now()); err != nil {
					t.Fatal(err)
				}
				if err = sr.SetMemoryLimit(ctx, cid, op.ToMemory); err != nil {
					t.Fatal(err)
				}
			}
			if tc.attachFailed {
				failed := errors.New("reattach failed")
				e.rt.mu.Lock()
				e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) { return nil, failed }
				e.rt.mu.Unlock()
				err = e.sched.wakeAfterSize(ctx, entry)
				e.rt.mu.Lock()
				e.rt.attachHook = nil
				e.rt.mu.Unlock()
				if !errors.Is(err, failed) || !sr.isSaved(cid) {
					t.Fatalf("wake = %v, saved = %v, want a failed reattach and a saved VM", err, sr.isSaved(cid))
				}
			}
			if tc.phase == store.SizeOpReverting {
				if _, err = e.db.AdvanceSizeOp(ctx, op.ID, store.SizeOpStarting, store.SizeOpReverting, "the start failed", e.sched.cfg.Now()); err != nil {
					t.Fatal(err)
				}
				if !tc.attachFailed {
					if err = sr.SetMemoryLimit(ctx, cid, op.FromMemory); err != nil {
						t.Fatal(err)
					}
				}
			}
			// Leave the sidecar asleep across Start, before recordAwake.
			if !tc.attachFailed {
				if err = sr.Start(ctx, cid); err != nil {
					t.Fatal(err)
				}
			}
			s := e.restartACP(t)
			if ops := e.sizeOps(t, run); len(ops) != 1 || ops[0].State != tc.want {
				t.Fatalf("after recovery: %+v, want %s", ops, tc.want)
			}
			if saved := sr.isSaved(cid); sr.saveCount() != 1 || saved != !tc.attachFailed || s.Sleep(run).Saved != saved {
				t.Fatalf("after %d saves: VM saved = %v, sleep = %+v", sr.saveCount(), saved, s.Sleep(run))
			}
			e.prompt(t, s, run, "after the restart")
			want := op.FromMemory
			if tc.want == store.SizeOpDone {
				want = op.ToMemory
			}
			if limit, err := sr.MemoryLimit(ctx, cid); err != nil || limit != want || containerState(e.container(t, run)) != "running" || sr.isSaved(cid) {
				t.Fatalf("after the wake: limit %d, %v, want the same VM running at %d", limit, err, want)
			}
		})
	}
}
