package contextlevel_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/contextlevel"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// TestTreeAnotherMemberOnceControlledStaysTeam takes the lease the way the
// server does: the tree mark is written inside the lease's authorize step,
// so the lease is never granted without its mark.
func TestTreeAnotherMemberOnceControlledStaysTeam(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	db, openErr := storetest.Open(path)
	if openErr != nil {
		t.Fatal(openErr)
	}
	ws := &domain.Workspace{Name: "demo"}
	if err := db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	alice := &domain.Member{DisplayName: "Alice", Role: domain.RoleCollaborator}
	bob := &domain.Member{DisplayName: "Bob", Role: domain.RoleCollaborator}
	for _, m := range []*domain.Member{alice, bob} {
		if err := db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	rn := &domain.Run{WorkspaceID: ws.ID, MemberID: alice.ID, Task: "fix the parser", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunRunning}
	if err := db.CreateRun(ctx, rn); err != nil {
		t.Fatal(err)
	}

	leases := control.New(control.Config{})
	take := func(m *domain.Member) {
		t.Helper()
		_, _, err := leases.AcquireAuthorized(string(rn.ID), string(m.ID), "session-"+string(m.ID), true, 0, func() error {
			if m.ID == rn.MemberID {
				return nil
			}
			return db.MarkTree(ctx, contextlevel.Root(rn), store.TreeMarkControl, m.ID, time.Now())
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	level := func(step string) {
		t.Helper()
		r := &contextlevel.Resolver{Trees: db, Holder: func(id domain.RunID) domain.MemberID {
			s, _ := leases.Status(string(id))
			return s.MemberID
		}}
		ref := contextlevel.Ref{Member: alice.ID, Kind: contextlevel.KindConversation, Generation: time.Now().UnixNano()}
		if err := db.Open(ctx, ref, contextlevel.Seen{Level: contextlevel.Server, Method: "start"}); err != nil {
			t.Fatal(err)
		}
		seen, err := r.Runs(ctx, alice.ID, []*domain.Run{rn})
		if err != nil {
			t.Fatal(err)
		}
		seen.Method, seen.Ref = "run.get", string(rn.ID)
		got, err := db.Lower(ctx, ref, seen)
		if err != nil {
			t.Fatal(err)
		}
		if got.Level != contextlevel.Team {
			t.Fatalf("%s: alice's new context after reading her run is %s; want team", step, got.Level)
		}
	}

	take(alice)
	if s, err := (&contextlevel.Resolver{Trees: db}).Runs(ctx, alice.ID, []*domain.Run{rn}); err != nil || s.Level != contextlevel.Own {
		t.Fatalf("before anyone else took the lease alice's run = %+v, %v; want own", s, err)
	}
	take(bob)
	level("bob holds the lease")
	take(alice)
	level("alice took the lease back")

	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, openErr = store.Open(path); openErr != nil {
		t.Fatal(openErr)
	}
	t.Cleanup(func() { _ = db.Close() })
	leases = control.New(control.Config{})
	level("after a restart")
}
