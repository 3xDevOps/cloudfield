package sshd

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// Only a super admin may own a session whose limits are above the server's:
// a handoff to anyone else is refused, whoever hands it off.
func TestAHandoffAboveTheServersLimitsGoesOnlyToASuperAdmin(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.RunLimits = domain.RunLimits{CPUs: 2, MemoryBytes: 4 << 30, Pids: 1024} })
	ctx := t.Context()
	_, sam := addMember(t, e, "Sam", domain.RoleSuperAdmin, false)
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	_, zoe := addMember(t, e, "Zoe", domain.RoleSuperAdmin, false)
	cpus := 4.0
	if _, err := e.db.UpdateServerRunLimits(ctx, sam.ID, &cpus, nil, nil); err != nil {
		t.Fatal(err)
	}
	above := domain.RunLimits{CPUs: 16, MemoryBytes: 32 << 30, Pids: 8192}
	run := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: sam.ID, Task: "big build", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-big-build", Limits: above,
	}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	handoff := func(by, to *domain.Member) error {
		return handlerCallJSON(t, e, by.ID, protocol.MethodRunHandoff, protocol.RunHandoffParams{RunID: string(run.ID), ToMemberID: string(to.ID)}, nil)
	}
	owner := func() *domain.Run {
		t.Helper()
		row, err := e.db.GetRun(ctx, run.ID)
		if err != nil {
			t.Fatal(err)
		}
		return row
	}
	want := func(by, to *domain.Member) {
		t.Helper()
		err := handoff(by, to)
		var pe *protocol.Error
		msg := "run.handoff: cannot hand off to " + to.DisplayName + ": the session's limits (16 CPUs, 32 GiB memory, 8192 processes) are above the server's (4 CPUs, 4 GiB memory, 1024 processes); only a super admin can take it"
		if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || pe.Message != msg {
			t.Fatalf("%s hands the session to %s: %v; want denied with %q", by.DisplayName, to.DisplayName, err, msg)
		}
		if got := owner().MemberID; got != sam.ID {
			t.Fatalf("after a refused handoff the session is owned by %s, want %s", got, sam.ID)
		}
	}
	want(sam, bob)
	// Ada is the seeded member, an admin but not a super admin, taking the
	// session for herself.
	want(e.member, e.member)

	if err := handoff(e.member, zoe); err != nil {
		t.Fatalf("an admin hands the session to a super admin: %v", err)
	}
	if row := owner(); row.MemberID != zoe.ID || row.Limits != above {
		t.Fatalf("handed to a super admin, the session is owned by %s with %+v; want %s with %+v", row.MemberID, row.Limits, zoe.ID, above)
	}
}

// The refusal never prints a memory limit that is above the server's as the
// same number.
func TestAHandoffRefusalTellsTheMemoryLimitsApart(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.RunLimits = domain.RunLimits{CPUs: 1, MemoryBytes: 1024 << 20, Pids: 1024} })
	ctx := t.Context()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	run := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "a little more", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-a-little-more", Limits: domain.RunLimits{MemoryBytes: 1028 << 20},
	}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunHandoff, protocol.RunHandoffParams{RunID: string(run.ID), ToMemberID: string(bob.ID)}, nil)
	var pe *protocol.Error
	msg := "run.handoff: cannot hand off to Bob: the session's limits (1.004 GiB memory) are above the server's (1 CPU, 1 GiB memory, 1024 processes); only a super admin can take it"
	if !errors.As(err, &pe) || pe.Code != protocol.CodeDenied || pe.Message != msg {
		t.Fatalf("hand a session with 1028 MiB to a collaborator over a 1024 MiB limit: %v; want denied with %q", err, msg)
	}
}

// Memory sizes that differ but are the same float64 must not keep the
// text loop running.
func TestLimitsTextsEndsForMemoryBeyondFloat64Precision(t *testing.T) {
	done := make(chan [2]string, 1)
	go func() {
		a, b := limitsTexts(domain.RunLimits{MemoryBytes: 1<<53 + 1}, domain.RunLimits{MemoryBytes: 1 << 53})
		done <- [2]string{a, b}
	}()
	select {
	case got := <-done:
		if want := "8388608 GiB memory"; got[0] != want || got[1] != want {
			t.Fatalf("limitsTexts(1<<53 + 1, 1<<53) = %q, %q; want %q for both", got[0], got[1], want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("limitsTexts(1<<53 + 1, 1<<53) did not return within 10s")
	}
}

// A field the session does not set, or sets at the server's limit, is not
// above it.
func TestAHandoffWithinTheServersLimitsGoesToAnyMember(t *testing.T) {
	e := newTestEnv(t, func(c *Config) { c.RunLimits = domain.RunLimits{CPUs: 2, MemoryBytes: 4 << 30, Pids: 1024} })
	ctx := t.Context()
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	run := &domain.Run{
		WorkspaceID: e.ws.ID, MemberID: e.member.ID, Task: "small build", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Branch: "cloudfield/run-small-build", Limits: domain.RunLimits{CPUs: 2},
	}
	if err := e.db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := handlerCallJSON(t, e, e.member.ID, protocol.MethodRunHandoff, protocol.RunHandoffParams{RunID: string(run.ID), ToMemberID: string(bob.ID)}, nil); err != nil {
		t.Fatalf("hand a session within the server's limits to a collaborator: %v", err)
	}
}
