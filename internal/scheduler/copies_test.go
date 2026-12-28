package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
)

// A VM session's final commit collects its working copies first, with
// the commit's message, so their commits reach the checkout's branches
// before the end saves those; a checkout on the server has none.
func TestTheFinalCommitCollectsWorkingCopiesFirst(t *testing.T) {
	e := newTestEnv(t, nil)
	run, _ := e.launchFake(t, "vm session")
	collected := func() []string {
		e.git.mu.Lock()
		defer e.git.mu.Unlock()
		return e.git.collected[run.ID]
	}
	e.sched.finalCommitPublish(t.Context(), run.ID, "wip: on the server")
	if got := collected(); len(got) != 0 {
		t.Fatalf("a checkout on the server was collected: %v", got)
	}
	e.git.mu.Lock()
	e.git.vm = true
	e.git.mu.Unlock()
	commits := len(e.git.commitsFor(run.ID))
	e.sched.finalCommitPublish(t.Context(), run.ID, "wip: vm session")
	got := collected()
	if len(got) != 1 || !strings.HasPrefix(got[0], "wip: vm session") || !strings.HasSuffix(got[0], fmt.Sprintf("(after %d commits)", commits)) {
		t.Fatalf("collected %v, want the final commit's message before its commit", got)
	}
	if len(e.git.commitsFor(run.ID)) != commits+1 {
		t.Fatalf("the final commit did not follow the collect")
	}
}

// A capture boot's deadline, which a person is told, covers the collect
// of the working copies as well as the commit and publication after it.
func TestACaptureBootsDeadlineCoversTheCollect(t *testing.T) {
	t.Parallel()
	e, vr, _, _ := newVMEnv(t, nil)
	run, c := e.launchFake(t, "captured")
	c.exitNow(0)
	r := e.waitTerminal(t, run.ID)
	// The fake git finds the VM it commits through by the session's name:
	// the end's own VM goes first, and the stopped VM the capture boots
	// takes its name.
	waitFor(t, "the ended session's VM removed", func() bool { return e.rt.byName(string(run.ID)) == nil })
	cid, err := vr.Create(t.Context(), runtime.Spec{Name: string(run.ID), CreationKey: string(run.ID), Image: "img", Command: []string{"sleep", "infinity"}})
	if err != nil {
		t.Fatal(err)
	}
	job := &captureJob{done: make(chan struct{})}
	var collect, deadline time.Time
	e.git.mu.Lock()
	e.git.collectHook = func(ctx context.Context, id domain.RunID) {
		e.sched.mu.Lock()
		deadline = job.deadline
		e.sched.mu.Unlock()
		collect, _ = ctx.Deadline()
	}
	e.git.mu.Unlock()
	if err = e.sched.runCaptureJob(job, vr, r, cid); err != nil {
		t.Fatal(err)
	}
	if collect.IsZero() || deadline.Before(collect.Add(finalCommitTimeout+finalPublishTimeout-time.Second)) {
		t.Fatalf("the capture gives up by %v, the collect's budget ends %v: the commit and publication after it do not fit", deadline, collect)
	}
}
