package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/runtime"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// nothingPublished fails when the server committed in spare's checkout or
// published it.
func (e *testEnv) nothingPublished(t *testing.T, spare domain.RunID) {
	t.Helper()
	if commits, published := e.git.commitsFor(spare), e.git.publishedCount(spare); len(commits) != 0 || published != 0 {
		t.Fatalf("removing the spare committed %q and published %d times, want neither", commits, published)
	}
}

// A spare no launch claimed goes as it is: its removal commits nothing in
// its checkout and publishes nothing, and what it holds in the workspace's
// repository is released while its row still says it is a spare.
func TestRemovingASpareCommitsAndPublishesNothing(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	var rowAtRelease atomic.Pointer[domain.Run]
	e.git.mu.Lock()
	e.git.releaseHook = func(run domain.RunID) {
		if row, err := e.sched.cfg.Store.GetRun(context.Background(), run); err == nil {
			rowAtRelease.Store(row)
		}
	}
	e.git.mu.Unlock()
	e.sched.DropSpares(t.Context(), e.member.ID, true)
	e.waitNoSpares(t)
	if row := rowAtRelease.Load(); row == nil || row.ID != spare || !row.Spare {
		t.Fatalf("the spare's row when its refs were released = %+v, want it there and a spare", row)
	}
	e.nothingPublished(t, spare)
}

// The spare a server left is removed the same way when the next server
// cannot take it up: its VM is gone, as after the host restarted, or the
// server supervises nothing of it.
func TestRemovingALeftoverSpareCommitsAndPublishesNothing(t *testing.T) {
	t.Parallel()
	t.Run("its VM is gone at the restart", func(t *testing.T) {
		t.Parallel()
		e, rt := newSpareEnv(t)
		e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
		spare := e.waitSpare(t)
		cid := e.cid(t, spare)
		if err := e.sched.Close(); err != nil {
			t.Fatal(err)
		}
		if err := rt.Destroy(t.Context(), cid); err != nil {
			t.Fatal(err)
		}
		cfg := e.cfg
		cfg.PTY = newFakePTY()
		cfg.PTY.(*fakePTY).logDir = e.pty.logDir
		next, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = next.Close() })
		startScheduler(t, next)
		<-next.RecoveryReady()
		waitFor(t, "the leftover spare to go", func() bool {
			spares, err := next.cfg.Store.ListSpareRuns(t.Context())
			return err == nil && len(spares) == 0
		})
		e.nothingPublished(t, spare)
	})
	t.Run("nothing supervises it", func(t *testing.T) {
		t.Parallel()
		e, _ := newSpareEnv(t)
		e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
		spare := e.waitSpare(t)
		e.sched.mu.Lock()
		delete(e.sched.runs, spare)
		e.sched.mu.Unlock()
		e.sched.removeSpareRun(spare)
		if _, err := e.sched.cfg.Store.GetRun(t.Context(), spare); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("the spare's row: %v, want it gone", err)
		}
		e.nothingPublished(t, spare)
	})
}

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
	e.nothingPublished(t, spare)
	if _, err := rt.get(cid); !errors.Is(err, runtime.ErrNotFound) {
		t.Fatalf("the spare's sandbox: %v, want it gone", err)
	}
	if renames := slices.DeleteFunc(rt.execRuns(), func(c fakeExecCall) bool { return len(c.argv) < 2 || c.argv[0] != "git" || c.argv[1] != "branch" }); len(renames) != 0 {
		t.Fatalf("the VM's checkout was renamed by %+v before the row was claimed", renames)
	}
}

// The checkout in the VM is renamed once the row is claimed. A VM that
// cannot rename it fails that session, as anything after the claim does:
// the task never reaches an agent on the name the spare was made with.
func TestAClaimWhoseCheckoutCannotBeRenamedFailsTheSession(t *testing.T) {
	t.Parallel()
	e, rt := newSpareEnv(t)
	e.opened(t, e.launchClaude(t, "say pong", domain.LaunchOptions{}).ID)
	spare := e.waitSpare(t)
	agent := &rt.all()[len(rt.all())-1].wire
	rt.fakeRuntime.mu.Lock()
	rt.execHandler = func(_ runtime.ID, argv []string) (int, string, error) {
		if argv[0] == "git" {
			if row, err := e.sched.cfg.Store.GetRun(t.Context(), spare); err != nil || row.Status != domain.RunProvisioning {
				t.Errorf("session at checkout rename = %v, %v, want provisioning", row, err)
			}
			return 128, "", nil
		}
		return 0, "", nil
	}
	rt.fakeRuntime.mu.Unlock()
	_, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong again", "claude", domain.LaunchACP, domain.LaunchOptions{})
	if err == nil || !strings.Contains(err.Error(), "session "+string(spare)+" failed") || !strings.Contains(err.Error(), "git branch in the session's checkout exited 128") {
		t.Fatalf("the launch = %v, want the claimed session's failure to rename its checkout", err)
	}
	if row := e.waitTerminal(t, spare); row.Task != "say pong again" || row.Spare {
		t.Fatalf("the failed session = %+v, want the launch's own", row)
	}
	if prompts := agent.prompts(t); len(prompts) != 0 {
		t.Fatalf("the agent was prompted %v on a checkout that kept the spare's branch name", prompts)
	}
}

// Removing a spare restarts the stall's clock as a save does: the stall's
// average takes seconds to fall, so the next check must not save a member's
// session on the numbers the spare was removed for. Only a stall that lasts
// again saves one. Not parallel: it points procRoot at a fake procfs.
func TestTheGuardWaitsOutTheStallAgainAfterItRemovedASpare(t *testing.T) {
	proc := t.TempDir()
	procRoot = proc
	t.Cleanup(func() { procRoot = isolatedProcRoot })
	e, rt := newSpareEnv(t)
	session, spare := spareAndSession(t, e, rt)
	rt.setAvailable(20 << 30)
	writeMemoryStall(t, proc, "80.00")
	lasting := func() {
		e.sched.vmMemoryMu.Lock()
		e.sched.vmMemoryStallSince = time.Now().Add(-memoryStallFor)
		e.sched.vmMemoryMu.Unlock()
	}

	lasting()
	e.sched.guardVMMemory(t.Context())
	e.waitNoSpares(t)
	e.sched.guardVMMemory(t.Context())
	if got := rt.did(); !slices.Equal(got, []string{"destroy " + string(spare)}) {
		t.Fatalf("the check after the spare was removed did %q, want nothing more: the stall has not lasted again", got)
	}

	lasting()
	e.sched.guardVMMemory(t.Context())
	if got := rt.did(); !slices.Equal(got, []string{"destroy " + string(spare), "save " + string(session)}) {
		t.Fatalf("with the stall lasting again the guard did %q, want the session saved", got)
	}
}
