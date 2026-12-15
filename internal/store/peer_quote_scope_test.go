package store

import (
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
)

func TestTeamOffWorkspaceGrantChanges(t *testing.T) {
	f := newPeerFixture(t)
	ctx, ws, member := t.Context(), f.r.Workspace, f.b.Member
	if err := f.DB.RevokeWorkspaceGrant(ctx, ws, member, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.DB.GrantWorkspace(ctx, ws, member, ""); err != nil {
		t.Fatal(err)
	}
	access, err := f.DB.MemberWorkspaces(ctx, member)
	if err != nil || !access.Granted[ws] {
		t.Fatalf("workspace access = %+v, %v", access, err)
	}
	checkPeerOff(t, f.DB)
}

func TestTeamQuotesRequireContinuousWorkspaceAccess(t *testing.T) {
	for _, tc := range []struct {
		name       string
		note, role bool
	}{
		{name: "session subject"},
		{name: "team note", note: true},
		{name: "session subject with role change", role: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPeerMemory(t)
			ctx := t.Context()
			enableTeamForTest(t, f.DB)
			extra := &domain.Workspace{Name: "extra"}
			if err := f.DB.CreateWorkspace(ctx, extra); err != nil {
				t.Fatal(err)
			}
			for _, member := range []domain.MemberID{f.b.Member, f.r.To} {
				if err := f.DB.GrantWorkspace(ctx, extra.ID, member, ""); err != nil {
					t.Fatal(err)
				}
			}
			run := mustCreateRun(t, f.DB, f.r.Workspace, f.r.To, domain.RunCompleted)
			if err := f.DB.SetRunRepos(ctx, run.ID, []domain.RunRepo{{WorkspaceID: extra.ID}}); err != nil {
				t.Fatal(err)
			}
			member := f.b.Member
			if tc.note {
				member = f.r.To
				mustAddNote(t, f.DB, &Memory{WorkspaceID: f.r.Workspace, AuthorID: member, RunID: run.ID,
					Kind: MemoryPreference, Body: "Queue work"})
			} else {
				f.r.Subject.Run = run.ID
				f.share(t, personWrite(memstore.KindProcedure, f.r.Topic, "Queue work"))
			}
			first, err := f.policy.AskShared(ctx, f.b, f.r, allowQuote)
			if err != nil || first.Answer == nil {
				t.Fatalf("quote = %+v, %v", first, err)
			}
			f.r.Key = "repeat"
			reuse, fresh, err := f.Reserve(ctx, f.b, f.r)
			if err != nil || fresh || reuse.Answer == nil || reuse.ID == first.ID {
				t.Fatalf("reuse = %+v, fresh %t, %v", reuse, fresh, err)
			}

			f.DB.memory.team.Store(false)
			if tc.role {
				for _, id := range []domain.MemberID{f.admin.Member, member} {
					if _, err := f.DB.SetMemberRole(ctx, id, domain.RoleSuperAdmin, ""); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := f.DB.RevokeWorkspaceGrant(ctx, extra.ID, member, ""); err != nil {
				t.Fatal(err)
			}
			if tc.role {
				f.count(t, "peer_answer", 1)
				if _, err := f.DB.SetMemberRole(ctx, member, domain.RoleCollaborator, ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.DB.GrantWorkspace(ctx, extra.ID, member, ""); err != nil {
				t.Fatal(err)
			}
			f.count(t, "peer_answer", 0)
			got, err := f.policy.AskShared(ctx, f.b, f.r, allowQuote)
			if err != nil || got != (PeerReceipt{State: "unavailable"}) {
				t.Fatalf("Team off = %+v, %v", got, err)
			}
			enableTeamForTest(t, f.DB)
			f.checkWithdrawn(t, []string{first.ID, reuse.ID})
		})
	}
}
