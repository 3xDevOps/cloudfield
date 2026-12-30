package scheduler

import (
	"cmp"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/artifact"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func sizeStateObjects(t *testing.T) func(*Config) {
	t.Helper()
	objects, err := artifact.OpenLocal(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return func(cfg *Config) {
		cfg.StateObjects, cfg.StatePoints = objects, testPoints{}
	}
}

func (r *sizeRuntime) WithStoppedState(_ context.Context, id runtime.ID, visit func(*os.File, uint64, bool) error) error {
	r.sizeMu.Lock()
	defer r.sizeMu.Unlock()
	if r.poweredOff != id {
		return errors.New("the VM still serves its checkout")
	}
	r.captures = append(r.captures, cmp.Or(r.limits[id], sizeBase))
	return visit(nil, uint64(len(r.captures)), true)
}

func (r *sizeRuntime) checkSizeCaptures(t *testing.T, limits ...int64) {
	t.Helper()
	r.sizeMu.Lock()
	defer r.sizeMu.Unlock()
	if !slices.Equal(r.captures, limits) {
		t.Fatalf("stopped state read at limits %v, want %v", r.captures, limits)
	}
}

func TestASizeChangeWhoseStartFailsAfterBootIsUndone(t *testing.T) {
	t.Parallel()
	e, sr, _ := sizeEnv(t, sizeStateObjects(t))
	ctx := t.Context()
	cid := e.launchVM(t, sr.memoryRuntime, "say pong", 1<<30)
	run := e.runOf(t, cid)

	// The failed wake cannot save the new VM, so rollback must stop it.
	sr.saveMu.Lock()
	sr.saveErr = errors.New("save failed")
	sr.saveMu.Unlock()
	e.rt.mu.Lock()
	e.rt.attachHook = func(context.Context, runtime.ID) (runtime.Attachment, error) {
		e.rt.mu.Lock()
		e.rt.attachHook = nil
		e.rt.mu.Unlock()
		return nil, errors.New("reattach failed")
	}
	e.rt.mu.Unlock()
	if got, err := e.sched.SetRunSize(ctx, run, "", "mem-4", "the build needs it"); err != nil || got.Outcome != SizeAccepted {
		t.Fatalf("the ask = %+v, %v", got, err)
	}
	e.allowSize(t, run)
	op := e.waitSizeOp(t, run)
	if op.State != store.SizeOpUndone || !strings.Contains(op.Detail, "reattach failed") {
		t.Fatalf("the operation ended as %+v", op)
	}
	sr.checkSizeCaptures(t, sizeBase, 4<<30)
	if limit, err := sr.MemoryLimit(ctx, cid); err != nil || limit != sizeBase || containerState(e.container(t, run)) != "running" {
		t.Fatalf("after rollback the VM has %d bytes, %v, want it running at its launch size", limit, err)
	}
}
