package sshd

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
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

// A handoff takes the owner's context pack out of the session's files
// before ownership moves; one that cannot is refused and changes nothing.
func TestAHandoffRevokesThePackBeforeOwnershipMoves(t *testing.T) {
	for _, fails := range []bool{false, true} {
		t.Run(map[bool]string{false: "revoked", true: "not revoked"}[fails], func(t *testing.T) {
			e := newTestEnv(t, func(*Config) {})
			_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
			var ownerAtRevoke domain.MemberID
			e.runs.mu.Lock()
			e.runs.onRevoke = func(run domain.RunID) error {
				got, err := e.store.GetRun(t.Context(), run)
				if err != nil {
					return err
				}
				ownerAtRevoke = got.MemberID
				if fails {
					return errors.New("permission denied")
				}
				return nil
			}
			e.runs.mu.Unlock()
			err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
				RunID: string(e.run.ID), ToMemberID: string(om.ID),
			}, nil)
			got, gerr := e.store.GetRun(t.Context(), e.run.ID)
			if gerr != nil {
				t.Fatal(gerr)
			}
			if ownerAtRevoke != e.member.ID {
				t.Fatalf("the pack was revoked with owner %q; want it revoked while %s still owned the session", ownerAtRevoke, e.member.ID)
			}
			if fails {
				if err == nil || !strings.Contains(err.Error(), "permission denied") || got.MemberID != e.member.ID {
					t.Fatalf("handoff = %v, owner %s; want it refused with the error, ownership unchanged", err, got.MemberID)
				}
				return
			}
			if err != nil || got.MemberID != om.ID {
				t.Fatalf("handoff = %v, owner %s; want it done", err, got.MemberID)
			}
		})
	}
}
