package sshd

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A handoff that waits for a launch to give the session's agent its first
// delivery holds up no other session's launch and no other call that
// takes the authorization mutex.
func TestAHandoffWaitingOnAFirstDeliveryHoldsUpNoOtherCall(t *testing.T) {
	e := newTestEnv(t, nil)
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	entered, delivered := make(chan struct{}), make(chan struct{})
	deliver := sync.OnceFunc(func() { close(delivered) })
	t.Cleanup(deliver)
	e.runs.mu.Lock()
	e.runs.onHold = func(ctx context.Context, run domain.RunID) (func(), error) {
		if run != e.run.ID {
			return func() {}, nil
		}
		close(entered)
		select {
		case <-delivered:
			return func() {}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	e.runs.mu.Unlock()
	handing, other := controlAs(t, e, e.signer), controlAs(t, e, e.signer)
	handoff := make(chan error, 1)
	go func() {
		handoff <- handing.Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
			RunID: string(e.run.ID), ToMemberID: string(om.ID),
		}, nil)
	}()
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the handoff never waited on the session's ownership")
	}
	calls := make(chan error, 1)
	go func() {
		if err := other.Call(protocol.MethodRunLaunch, protocol.RunLaunchParams{
			WorkspaceID: string(e.ws.ID), Task: "another thing", Harness: "claude", Mode: "tui",
		}, nil); err != nil {
			calls <- err
			return
		}
		calls <- other.Call(protocol.MethodAccountRevoke, protocol.AccountMemberParams{MemberID: string(om.ID)}, nil)
	}()
	select {
	case err := <-calls:
		if err != nil {
			t.Fatalf("a call during the handoff's wait: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("another session's launch or an account revoke waited on the handoff")
	}
	deliver()
	if err := <-handoff; err != nil {
		t.Fatalf("handoff after the first delivery: %v", err)
	}
	if got, err := e.store.GetRun(t.Context(), e.run.ID); err != nil || got.MemberID != om.ID {
		t.Fatalf("owner after the handoff = %v (%v); want %s", got, err, om.ID)
	}
}

// A handoff waits a bounded time for a first delivery and, past it, fails
// saying what it waited for, leaving the session with its owner.
func TestAHandoffThatOutwaitsAFirstDeliveryFailsSayingWhy(t *testing.T) {
	e := newTestEnv(t, nil)
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	e.runs.mu.Lock()
	e.runs.onHold = func(ctx context.Context, run domain.RunID) (func(), error) {
		if dl, ok := ctx.Deadline(); !ok || time.Until(dl) > handoffOwnershipWait {
			t.Error("the handoff waits on the session's ownership with no bound")
			return func() {}, nil
		}
		return nil, context.DeadlineExceeded
	}
	e.runs.mu.Unlock()
	err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(om.ID),
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "handoff waits for the session's first delivery: context deadline exceeded") {
		t.Fatalf("handoff = %v; want it to say it outwaited the first delivery", err)
	}
	if got, gerr := e.store.GetRun(t.Context(), e.run.ID); gerr != nil || got.MemberID != e.member.ID {
		t.Fatalf("owner after the failed handoff = %v (%v); want %s", got, gerr, e.member.ID)
	}
}
