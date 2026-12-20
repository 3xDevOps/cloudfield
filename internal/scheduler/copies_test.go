package scheduler

import (
	"fmt"
	"strings"
	"testing"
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
