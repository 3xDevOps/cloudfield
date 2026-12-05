package sshd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/control"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A handoff while a launch gives the session's agent its first context is
// refused at once with that reason, and changes nothing: not the owner,
// the co-authors, the handoff outbox or control of the session.
func TestAHandoffDuringAFirstDeliveryIsRefusedAndChangesNothing(t *testing.T) {
	ctl := control.New(control.Config{})
	e := newTestEnv(t, func(c *Config) { c.Control = ctl })
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	if _, _, err := ctl.Acquire(string(e.run.ID), string(e.member.ID), "terminal-1", false); err != nil {
		t.Fatal(err)
	}
	before, _ := ctl.Status(string(e.run.ID))
	e.runs.mu.Lock()
	e.runs.onHold = func(domain.RunID) (func(), bool) { return nil, false }
	e.runs.mu.Unlock()
	err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(om.ID),
	}, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Message != "the session is still giving its first context; hand it off again in a moment" {
		t.Fatalf("handoff = %v; want exactly the first-context refusal", err)
	}
	if got, gerr := e.store.GetRun(t.Context(), e.run.ID); gerr != nil || got.MemberID != e.member.ID {
		t.Fatalf("owner after the refusal = %v (%v); want %s", got, gerr, e.member.ID)
	}
	if pending, lerr := e.db.ListPendingHandoffOutbox(t.Context(), 10); lerr != nil || len(pending) != 0 {
		t.Fatalf("handoff outbox after the refusal = %v (%v); want none", pending, lerr)
	}
	if calls := e.runs.Calls(); slices.ContainsFunc(calls, func(c string) bool { return strings.HasPrefix(c, "handoff:") }) {
		t.Fatalf("calls %v; want no co-author change", calls)
	}
	if after, _ := ctl.Status(string(e.run.ID)); after != before {
		t.Fatalf("control after the refusal = %+v; want %+v", after, before)
	}
}
