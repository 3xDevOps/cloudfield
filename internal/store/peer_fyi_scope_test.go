package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/peer"
)

func (f *peerPolicyFixture) addFYIRepo(t *testing.T, members ...domain.MemberID) domain.WorkspaceID {
	t.Helper()
	ctx := t.Context()
	extra := &domain.Workspace{Name: "extra"}
	if err := f.DB.CreateWorkspace(ctx, extra); err != nil {
		t.Fatal(err)
	}
	for _, member := range members {
		if err := f.DB.GrantWorkspace(ctx, extra.ID, member, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.DB.SetRunRepos(ctx, f.r.Subject.Run, []domain.RunRepo{{WorkspaceID: extra.ID}}); err != nil {
		t.Fatal(err)
	}
	return extra.ID
}

func (f *peerPolicyFixture) checkFYIUnavailable(t *testing.T, id string) {
	t.Helper()
	f.countFYI(t, f.r.To, 0)
	b := peer.Binding{Member: f.r.To, Turn: "turn-b"}
	if got, err := f.policy.ReadFYI(t.Context(), b, id, f.readTurn); !errors.Is(err, peer.ErrUnavailable) || got != (peer.FYI{}) {
		t.Fatalf("read = %+v, %v", got, err)
	}
	f.count(t, "audit WHERE method='assistant.peer.fyi.read'", 0)
}

func TestFYISendRequiresSharedSessionAccess(t *testing.T) {
	for _, scope := range []string{"sender", "recipient", "session", "pull request"} {
		t.Run(scope, func(t *testing.T) {
			f := newFYI(t)
			enableTeamForTest(t, f.DB)
			f.enroll(t)
			switch scope {
			case "sender":
				f.addFYIRepo(t, f.r.To)
			case "recipient":
				f.addFYIRepo(t, f.b.Member)
			case "session":
				f.r.Subject.Run = "run-other"
			case "pull request":
				f.r.Subject.Repository, f.r.Subject.Number = "demo/api", 15
			}
			f.sendFYI(t, f.Check)
			f.count(t, "peer_request WHERE recipient_visible", 0)
			f.count(t, "peer_read", 0)
			f.countFYI(t, f.r.To, 0)
		})
	}
}

func TestFYIDeliveryRequiresCurrentSessionAccess(t *testing.T) {
	for _, scope := range []string{"sender", "recipient"} {
		t.Run(scope, func(t *testing.T) {
			f := newFYI(t)
			id := f.publishFYI(t)
			member := f.r.To
			if scope == "recipient" {
				member = f.b.Member
			}
			f.addFYIRepo(t, member)
			f.checkFYIUnavailable(t, id)
		})
	}
}

func TestFYIRequiresContinuousWorkspaceAccess(t *testing.T) {
	for _, scope := range []string{"sender", "recipient"} {
		t.Run(scope, func(t *testing.T) {
			f := newFYI(t)
			ctx := t.Context()
			member := f.b.Member
			if scope == "recipient" {
				member = f.r.To
				f.r.Subject.Run = mustCreateRun(t, f.DB, f.r.Workspace, member, domain.RunCompleted).ID
			}
			extra := f.addFYIRepo(t, f.b.Member, f.r.To)
			id := f.publishFYI(t)
			f.count(t, `peer_read r JOIN peer_request p ON p.id=r.request_id
				WHERE r.method='run.get' AND r.target=json_extract(p.subject, '$.run_id')
				AND r.as_member=p.from_member AND r.version='' AND r.at=p.created_at`, 1)
			f.count(t, "peer_scope s JOIN peer_request p ON p.id=s.request_id WHERE s.workspace_id<>p.workspace_id", 1)
			f.countFYI(t, f.r.To, 1)
			if err := f.DB.RevokeWorkspaceGrant(ctx, extra, member, ""); err != nil {
				t.Fatal(err)
			}
			f.count(t, "peer_request WHERE revoked", 1)
			if err := f.DB.GrantWorkspace(ctx, extra, member, ""); err != nil {
				t.Fatal(err)
			}
			f.checkFYIUnavailable(t, id)
			f.r.Key, f.r.Topic = "next", "release"
			f.sendFYI(t, f.Check)
			f.countFYI(t, f.r.To, 1)
		})
	}
}

func TestFYIReadRequiresSessionAccessAtRelease(t *testing.T) {
	f := newFYI(t)
	id := f.publishFYI(t)
	b := peer.Binding{Member: f.r.To, Turn: "turn-b"}
	check := func(ctx context.Context, tx *sql.Tx, caller peer.Binding, ws domain.WorkspaceID, subject peer.Subject) error {
		if err := f.readTurn(ctx, tx, caller, ws, subject); err != nil {
			return err
		}
		return upsertRunRepos(ctx, tx, subject.Run, []domain.RunRepo{{WorkspaceID: "other"}})
	}
	if got, err := f.policy.ReadFYI(t.Context(), b, id, check); !errors.Is(err, peer.ErrUnavailable) || got != (peer.FYI{}) {
		t.Fatalf("read = %+v, %v", got, err)
	}
	f.count(t, "audit WHERE method='assistant.peer.fyi.read'", 0)
}
