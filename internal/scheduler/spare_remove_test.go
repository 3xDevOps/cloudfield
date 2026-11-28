package scheduler

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/runtime"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// failingClaimStore fails the claim of a spare's row.
type failingClaimStore struct{ store.Store }

func (failingClaimStore) ClaimSpareRun(context.Context, *domain.Run) error {
	return errors.New("disk I/O error")
}

// The branch a claim makes exists before the row is claimed. When the row
// cannot be claimed the launch runs cold, and the spare goes with that
// branch: released as a spare, nothing committed or published.
func TestAClaimThatStopsAfterItsBranchWasMadeRemovesTheSpare(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t, func(cfg *Config) { cfg.Store = failingClaimStore{cfg.Store} })
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	cid := e.cid(t, spare)
	run := e.launchClaude(t, "say pong again", domain.LaunchOptions{})
	if run.ID == spare {
		t.Fatal("the launch claimed a spare whose row could not be claimed")
	}
	waitFor(t, "the spare to go", func() bool {
		_, err := e.sched.cfg.Store.GetRun(t.Context(), spare)
		return errors.Is(err, store.ErrNotFound)
	})
	if released := e.git.releasedSpares(); !slices.Contains(released, spare) {
		t.Fatalf("released spares = %v, want %s", released, spare)
	}
	if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the spare's sandbox: %v, want it gone", err)
	}
	if renames := slices.DeleteFunc(rt.execRuns(), func(c fakeExecCall) bool { return c.argv[0] != "git" }); len(renames) != 0 {
		t.Fatalf("the VM's checkout was renamed by %+v before the row was claimed", renames)
	}
}
