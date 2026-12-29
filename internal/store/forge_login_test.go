package store

import (
	"context"
	"slices"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	edgeproto "github.com/cloudfield-ai/cloudfield/internal/edge/proto"
)

func bindGitHub(t *testing.T, db *DB, m domain.MemberID, subject, login string) {
	t.Helper()
	if err := db.BindIdentity(context.Background(), &domain.Identity{Member: m, Provider: edgeproto.ProviderGitHub, Subject: subject, Login: login}); err != nil {
		t.Fatal(err)
	}
}

func TestForgeLoginMapIsKeyedByUserID(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	bindGitHub(t, db, ada.ID, "4242", "ada-gh")
	bindGitHub(t, db, bob.ID, "77", "4242")

	got, err := db.ForgeMembers(ctx, contextlevel.ForgeGitHub, 4242)
	if err != nil || !slices.Equal(got, []domain.MemberID{ada.ID}) {
		t.Fatalf("ForgeMembers(4242) = %v, %v; want ada only, never bob whose login reads 4242", got, err)
	}
	if got, err := db.ForgeMembers(ctx, contextlevel.ForgeGitHub, 5); err != nil || len(got) != 0 {
		t.Fatalf("ForgeMembers(unmapped) = %v, %v; want none", got, err)
	}
	if _, err := db.ForgeMembers(ctx, "gitlab", 4242); err == nil {
		t.Fatal("a forge with no sign-in mapped an id")
	}
}

func TestForgeAuthorMapsOnlyThroughSignIn(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	ada, bob := mustCreateMember(t, db), mustCreateMember(t, db)
	for _, m := range []domain.MemberID{ada.ID, bob.ID} {
		if err := db.GrantWorkspace(ctx, w.ID, m, ""); err != nil {
			t.Fatal(err)
		}
	}
	reaches := func(ctx context.Context, m domain.MemberID, ws domain.WorkspaceID) (bool, error) {
		access, err := db.MemberWorkspaces(ctx, m)
		return access.Owned[ws] || access.Granted[ws], err
	}
	r := &contextlevel.Resolver{Logins: db, Reaches: reaches}
	resolve := func(reader domain.MemberID) contextlevel.Level {
		t.Helper()
		s, err := r.Forge(ctx, reader, w.ID, []int64{4242})
		if err != nil {
			t.Fatal(err)
		}
		return s.Level
	}
	// A session's account reporting user id 4242 for ada is shown only:
	// nothing of it is stored, so the comment stays outside.
	if got := resolve(ada.ID); got != contextlevel.Outside {
		t.Fatalf("a comment by 4242 before any sign-in = %s; want outside", got)
	}
	bindGitHub(t, db, ada.ID, "4242", "ada-gh")
	if got := resolve(ada.ID); got != contextlevel.Own {
		t.Fatalf("for ada after her sign-in = %s; want own", got)
	}
	if got := resolve(bob.ID); got != contextlevel.Team {
		t.Fatalf("for bob after ada's sign-in = %s; want team", got)
	}
}
