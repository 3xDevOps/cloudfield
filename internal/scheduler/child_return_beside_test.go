package scheduler

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// A finished subsession that runs in its parent's VM ends with it, whatever
// kept it open: its tree is committed first, and it leaves no open session
// without a sandbox. What a close warns of says so.
func TestAFinishedSubsessionInItsParentsVMEndsWithIt(t *testing.T) {
	t.Parallel()
	for _, how := range []string{"closed", "killed"} {
		t.Run(how, func(t *testing.T) {
			t.Parallel()
			e, rt, vms := newHelperEnv(t)
			ctx := t.Context()
			parent := e.launchACP(t, "lead the work")
			waitItems(t, e.sched, parent.ID, "the lead's turn", turnEnded("end_turn", 1))
			dir, err := os.MkdirTemp("", "sb-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			r := &returnEnv{testEnv: e, lead: parent.ID, dir: dir, wakes: make(chan domain.RunID, 8)}
			reserved, _, err := e.db.ReserveChild(ctx, &domain.ChildReservation{
				ParentRunID: parent.ID, RootRunID: parent.ID, TreeKey: string(parent.ID), WorkspaceID: e.ws.ID, OwnerID: e.member.ID, AccountID: e.member.ID,
				Harness: "fake", Mode: domain.LaunchACP, Purpose: "review", Task: "review", IdempotencyKey: "review", RequestHash: "review",
			})
			if err != nil {
				t.Fatal(err)
			}
			child, err := e.sched.LaunchWithOptions(ctx, e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP,
				domain.LaunchOptions{ReservedRunID: reserved.RunID, HelperHost: parent.ID})
			if err != nil {
				t.Fatal(err)
			}
			if err = e.db.SetChildState(ctx, child.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
				t.Fatal(err)
			}
			e.opened(t, child.ID)
			waitItems(t, e.sched, child.ID, "the subsession's turn", turnEnded("end_turn", 1))
			r.start(t)
			r.succeed(t, child.ID)
			waitFor(t, "the reason it stays open", func() bool { return strings.Contains(r.row(t, child.ID).KeptOpen, "parent's VM") })

			deps, err := e.db.CloseDependents(ctx, parent.ID, time.Now(), false)
			if err != nil || len(deps.Kept) != 0 || !slices.Equal(deps.Beside, []domain.RunID{child.ID}) || !slices.Contains(deps.Live, child.ID) {
				t.Fatalf("a close of the parent = %+v, %v; want the subsession to end with it", deps, err)
			}
			if how == "closed" {
				err = e.sched.CloseRun(ctx, parent.ID, e.member.ID, domain.RunAbandoned)
			} else {
				err = e.sched.Kill(ctx, parent.ID, e.member.ID)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, run := range []domain.RunID{parent.ID, child.ID} {
				deadline := time.Now().Add(20 * time.Second)
				for row := r.row(t, run); !row.Status.Terminal() || row.SandboxReleasedAt == nil; row = r.row(t, run) {
					if time.Now().After(deadline) {
						t.Fatalf("session %s is still %s (%s), released at %v, with place %+v", run, row.Status, row.Reason, row.SandboxReleasedAt, e.slot(t, child.ID))
					}
					time.Sleep(50 * time.Millisecond)
				}
			}
			if slot := e.slot(t, child.ID); slot.State != store.HelperRemoved {
				t.Fatalf("its place is %s, want removed", slot.State)
			}
			calls := vms.guest.made()
			if quiet, parked := slices.Index(calls, "quiesce"), slices.Index(calls, "park "+string(child.ID)); quiet < 0 || parked < quiet {
				t.Fatalf("guest calls = %v, want its work parked", calls)
			}
			rt.fakeRuntime.mu.Lock()
			committed := slices.ContainsFunc(rt.execRunCalls, func(c fakeExecCall) bool { return slices.Contains(c.argv, helperCommitScript) })
			rt.fakeRuntime.mu.Unlock()
			if !committed {
				t.Fatal("its files were not committed before its end")
			}
		})
	}
}

// A session whose VM a subsession runs in is not returned over its head.
func TestASubsessionThatHostsAnotherIsNotReturned(t *testing.T) {
	t.Parallel()
	e, _, _ := newHelperEnv(t)
	host := e.launchACP(t, "lead the work")
	waitItems(t, e.sched, host.ID, "the turn", turnEnded("end_turn", 1))
	if _, err := e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, e.member.ID, "say pong", "fake", domain.LaunchACP, domain.LaunchOptions{HelperHost: host.ID}); err != nil {
		t.Fatal(err)
	}
	entry := e.entryOf(host.ID)
	e.sched.mu.Lock()
	entry.activity, entry.idleReportID, entry.idleShown, entry.idleReason = domain.ActivityFinished, "r", true, reportedSuccessReason
	err := e.sched.returnableLocked(entry, host, timedRead{}, "r", terminalLines{})
	e.sched.mu.Unlock()
	if kept, ok := err.(*domain.KeptOpenError); !ok || kept.Reason != keptHosting { //nolint:errorlint // returned as it is
		t.Fatalf("returnable = %v, want it kept for %q", err, keptHosting)
	}
}
