package sshd

import (
	"context"
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func (c carryPREnv) askLocks() int {
	c.srv.carryAsks.mu.Lock()
	defer c.srv.carryAsks.mu.Unlock()
	return len(c.srv.carryAsks.held)
}

// TestCarryAskLocksEndWithTheRun: the lock of a pull request's merge asks
// is kept only while an ask holds or waits for it.
func TestCarryAskLocksEndWithTheRun(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	r := c.allowed(t)
	if n := c.askLocks(); n != 0 {
		t.Fatalf("%d ask locks after an ask, want 0", n)
	}
	c.github.snap.BaseRef = "dev"
	if _, err := c.srv.MergeCarriedPR(t.Context(), r); err == nil {
		t.Fatal("a tap on a request whose base changed merged")
	}
	if n := c.askLocks(); n != 0 {
		t.Fatalf("%d ask locks after a tap that asked again, want 0", n)
	}

	unlock, err := c.srv.carryAskLock(t.Context(), c.run.ID, r)
	if err != nil {
		t.Fatal(err)
	}
	left := errors.New("the caller left")
	ctx, leave := context.WithCancelCause(t.Context())
	leave(left)
	if _, err := c.srv.carryAskLock(ctx, c.run.ID, r); !errors.Is(err, left) {
		t.Fatalf("lock for a caller that left = %v, want %v", err, left)
	}
	if n := c.askLocks(); n != 1 {
		t.Fatalf("%d ask locks while one is held, want 1", n)
	}
	unlock()
	if n := c.askLocks(); n != 0 {
		t.Fatalf("%d ask locks after the last one is released, want 0", n)
	}
}

// TestCarryWithdrawFailureLeavesOneActionable: when the older merge
// requests of a pull request cannot be withdrawn, no new one is raised, so
// one request waits and the session gets the error.
func TestCarryWithdrawFailureLeavesOneActionable(t *testing.T) {
	c := newCarryPREnv(t, true)
	c.openCarriedPR(t)
	first, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{})
	if perr != nil {
		t.Fatal(perr)
	}
	c.carry.raised()
	c.carry.withdrawErr = errors.New("the store is read-only")
	c.github.snap.BaseRef = "dev"
	if got, perr := c.session(t, protocol.MethodCarryPRMerge, protocol.CarryPRMergeParams{}); perr == nil {
		t.Fatalf("asked after the base changed with a failing withdrawal: %+v, want an error", got)
	}
	waiting, err := c.carry.Waiting(t.Context(), c.run.ID)
	if err != nil || len(waiting) != 1 || waiting[0].ID != first.Requested {
		t.Fatalf("waiting = %+v, %v; want only %s", waiting, err, first.Requested)
	}
	if raised := c.carry.raised(); len(raised) != 0 {
		t.Fatalf("raised %v after the failed withdrawal, want none", raised)
	}

	r := c.carry.shown
	r.ID, r.State, r.DecidedBy = first.Requested, carry.RequestAllowed, c.member.ID
	if _, err = c.srv.MergeCarriedPR(t.Context(), r); err == nil {
		t.Fatal("a tap on a request whose base changed merged")
	}
	waiting, err = c.carry.Waiting(t.Context(), c.run.ID)
	if err != nil || len(waiting) != 1 || waiting[0].ID != first.Requested {
		t.Fatalf("waiting after the tap = %+v, %v; want only %s", waiting, err, first.Requested)
	}
}
