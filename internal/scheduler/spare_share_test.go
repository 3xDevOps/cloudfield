package scheduler

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// spareOnGrace gives Ada a ready spare on the account Grace shares with her,
// and returns Grace with the session that left it.
func spareOnGrace(t *testing.T, e *testEnv) (grace *domain.Member, first *domain.Run) {
	t.Helper()
	grace = &domain.Member{DisplayName: "Grace", PublicKey: testPublicKey(t), Color: "#3cb44b", Role: domain.RoleCollaborator}
	if err := e.db.CreateMember(t.Context(), grace); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ShareAccount(t.Context(), grace.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	home, err := e.cfg.Homes.Path(grace.ID)
	if err != nil {
		t.Fatal(err)
	}
	writeHomeFiles(t, home, ".claude/.credentials.json")
	first, err = e.sched.LaunchWithOptions(t.Context(), e.ws.ID, e.member.ID, grace.ID, "say pong", "claude", domain.LaunchACP,
		domain.LaunchOptions{RequestedAccount: grace.ID})
	if err != nil {
		t.Fatal(err)
	}
	e.opened(t, first.ID)
	spare, err := e.sched.cfg.Store.GetRun(t.Context(), e.waitSpare(t))
	if err != nil || spare.AccountMember() != grace.ID {
		t.Fatalf("the spare is %+v, %v; want one on Grace's account", spare, err)
	}
	return grace, first
}

// noSpareAhead opens Ada's launch dialog, as she does before her next
// launch, and fails when a sandbox is created for a spare: none is kept,
// and nothing of one is left.
func (e *testEnv) noSpareAhead(t *testing.T) {
	t.Helper()
	created := func() int {
		e.rt.mu.Lock()
		defer e.rt.mu.Unlock()
		return e.rt.seq
	}
	before := created()
	e.sched.SpareAhead(e.member.ID, e.ws.ID)
	waitFor(t, "the spare to be made or refused", func() bool {
		if e.spare() != "" {
			return true
		}
		spares, err := e.sched.cfg.Store.ListSpareRuns(t.Context())
		return !e.spareStarted() && err == nil && len(spares) == 0
	})
	if spare, after := e.spare(), created(); spare != "" || after != before {
		t.Fatalf("spare %q was made and %d sandboxes created, want none", spare, after-before)
	}
}

// A share is checked when a spare is made as when a session starts: after
// its owner revoked it, the grantee's spare on the account is gone, and
// the one tried when they are about to launch gets no sandbox.
func TestARevokedShareLeavesNoSpareOnTheAccount(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	grace, _ := spareOnGrace(t, e)
	if _, err := e.db.RevokeAccountShare(t.Context(), grace.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.recoveryReadyOnce.Do(func() { close(e.sched.recoveryReady) })
	e.sched.RevokeAccount(grace.ID, e.member.ID)
	e.waitNoSpares(t)
	e.noSpareAhead(t)
}

// A member is removed while a teammate keeps a spare on their account: the
// spare goes with the member's own, as its row would refuse the removal,
// and the teammate's next launch dialog makes none on that account.
func TestDroppingAMembersSparesTakesThoseOnTheirAccount(t *testing.T) {
	t.Parallel()
	e, _ := newSpareEnv(t)
	grace, first := spareOnGrace(t, e)
	admin := &domain.Member{DisplayName: "Root", PublicKey: testPublicKey(t), Color: "#4363d8", Role: domain.RoleSuperAdmin}
	if err := e.db.CreateMember(t.Context(), admin); err != nil {
		t.Fatal(err)
	}
	if err := e.sched.Kill(t.Context(), first.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.waitTerminal(t, first.ID)
	if err := e.sched.DeleteRun(t.Context(), first.ID, e.member.ID); err != nil {
		t.Fatal(err)
	}
	e.sched.DropSpares(t.Context(), grace.ID, true)
	e.noSpareAhead(t)
	if err := e.db.DeleteMember(t.Context(), grace.ID, admin.ID); err != nil {
		t.Fatalf("removing the member whose account a teammate's spare ran on: %v", err)
	}
}
