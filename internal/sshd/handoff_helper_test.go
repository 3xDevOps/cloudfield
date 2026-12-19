package sshd

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A session whose VM holds a helper keeps its owner: the handoff is refused
// with that reason before anything of the session changes.
func TestAHandoffOfASessionThatSharesItsVMIsRefused(t *testing.T) {
	e := newTestEnv(t, func(*Config) {})
	_, om := addMember(t, e, "Omar", domain.RoleCollaborator, false)
	helper := &domain.Run{WorkspaceID: e.run.WorkspaceID, MemberID: e.member.ID, Mode: domain.LaunchACP, Status: domain.RunQueued}
	if err := e.db.CreateRun(t.Context(), helper); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.PlaceHelper(t.Context(), helper.ID, e.run.ID, 0, "life", 8, time.Now()); err != nil {
		t.Fatal(err)
	}
	revoked := false
	e.runs.mu.Lock()
	e.runs.onRevoke = func(domain.RunID) error { revoked = true; return nil }
	e.runs.mu.Unlock()
	err := controlAs(t, e, e.signer).Call(protocol.MethodRunHandoff, protocol.RunHandoffParams{
		RunID: string(e.run.ID), ToMemberID: string(om.ID),
	}, nil)
	var perr *protocol.Error
	if !errors.As(err, &perr) || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "shares its VM with a subsession") {
		t.Fatalf("handoff = %v; want a refusal that names the shared VM", err)
	}
	if got, gerr := e.store.GetRun(t.Context(), e.run.ID); gerr != nil || got.MemberID != e.member.ID {
		t.Fatalf("owner after the refusal = %v (%v); want %s", got, gerr, e.member.ID)
	}
	if pending, lerr := e.db.ListPendingHandoffOutbox(t.Context(), 10); lerr != nil || len(pending) != 0 {
		t.Fatalf("handoff outbox after the refusal = %v (%v); want none", pending, lerr)
	}
	if revoked {
		t.Fatal("the refused handoff took the context pack out of the session's files")
	}
}
