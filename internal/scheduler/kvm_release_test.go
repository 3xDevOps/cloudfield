//go:build kvm

package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/runtime/vm"
)

// TestKVMAReleaseRemovesAHaltedVMAndResumeBuildsOne halts an idle Enhanced
// session's real VM, frees its sandbox as Free sandbox does and resumes it:
// the release removes the halted VM and leaves the session open, and the
// resume builds a new VM for the same session whose agent takes a prompt.
func TestKVMAReleaseRemovesAHaltedVMAndResumeBuildsOne(t *testing.T) {
	e, run, cid := kvmEnhancedSession(t, func(cfg *Config) {
		cfg.VMSleepAfter, cfg.VMUnloadAfter = 2*time.Second, time.Hour
	})
	vms := e.cfg.Runtime.(*vm.Runtime)
	e.sleepRun(t, run.ID)
	if !vms.Halted(t.Context(), cid) {
		t.Fatalf("the idle session is %+v, want its VM halted", e.sched.Sleep(run.ID))
	}
	if err := e.sched.Release(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Release: %v", err)
	}
	e.waitReleased(t, run.ID)
	if _, err := vms.FindByCreationKey(t.Context(), string(run.ID)); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the released session's VM: %v, want it removed", err)
	}
	if row, err := e.db.GetRun(t.Context(), run.ID); err != nil || row.Status.Terminal() || row.SandboxReleasedAt == nil {
		t.Fatalf("the released session's row %+v, %v; want it open with its release recorded", row, err)
	}

	if err := e.sched.Resume(t.Context(), run.ID, e.member.ID); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	waitAwake(t, e.sched, run.ID)
	next, err := vms.FindByCreationKey(t.Context(), string(run.ID))
	if err != nil {
		t.Fatalf("the resumed session's VM: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = vms.Destroy(ctx, next)
	})
	if _, err = e.sched.Inject(t.Context(), run.ID, e.member.ID, domain.AgentPrompt{Text: "after the release"}, false, nil); err != nil {
		t.Fatalf("a prompt to the resumed session: %v", err)
	}
	waitItems(t, e.sched, run.ID, "the turn in the new VM", turnEnded("end_turn", 2))
}
