package store

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestTheTaskADeletedCarriedSessionGaveStaysItsTrees(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ws := mustCreateWorkspace(t, db)
	ada := &domain.Member{DisplayName: "Ada", PublicKey: testKey(t, "ada"), Color: "#e6194b", Role: domain.RoleAdmin}
	cy := &domain.Member{DisplayName: "Cy", TailnetLogin: "cy@", Color: "#3cb44b", Role: domain.RoleAdmin}
	for _, m := range []*domain.Member{ada, cy} {
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	bob := mustCreateTeammate(t, db)
	root := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	mustSetCarried(t, db, ada.ID, root.ID, CarriedCarried, 0)
	child := childOf(t, db, root, ada.ID, "pangolin task the carried root gave")
	plain := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	plainChild := childOf(t, db, plain, ada.ID, "quokka task an ordinary root gave")
	for _, id := range []domain.RunID{child.ID, plainChild.ID} {
		if err = db.TransferRun(ctx, id, bob.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = db.UpdateRunStatus(ctx, id, domain.RunCompleted, "", "", nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []domain.RunID{root.ID, plain.ID} {
		if err = db.DeleteRun(ctx, id); err != nil {
			t.Fatal(err)
		}
	}

	check := func(db *DB, writer domain.MemberID, when string) {
		t.Helper()
		mustWroteCarried(t, db, root.ID, writer, "a deleted carried root, "+when)
		mustWroteCarried(t, db, plain.ID, "", "a deleted ordinary root, "+when)
		if searchFinds(t, db, ws.ID, bob.ID, "pangolin", child.ID) {
			t.Errorf("%s: another member's search finds the task a deleted carried root gave", when)
		}
		if !searchFinds(t, db, ws.ID, bob.ID, "quokka", plainChild.ID) {
			t.Errorf("%s: the subsession's owner's search does not find the task a deleted ordinary root gave", when)
		}
	}
	check(db, ada.ID, "as written")
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	check(db, ada.ID, "reopened")

	// The kept writer alone keeps search reading by the rule.
	for _, q := range []string{`UPDATE runs SET carried_writer = NULL`, `DELETE FROM carried_trees`, `DELETE FROM carry_sandboxes`} {
		if _, err = db.db.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if db, err = Open(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if db.CarriesNothing() {
		t.Error("a database that keeps a deleted carried session's writer carries nothing")
	}
	check(db, ada.ID, "with only the kept writer, reopened")

	now := time.Now()
	if err = db.CreateMergeCode(ctx, cy.ID, "code", now, now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	plan, err := db.PlanMerge(ctx, "code", ada.ID, "", now)
	if err != nil {
		t.Fatal(err)
	}
	pm, err := db.ProposeMerge(ctx, MergeProposal{CodeHash: "code", Proposer: ada.ID, Keep: cy.ID, Digest: plan.Digest, Now: now, Expires: now.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.AcceptMerge(ctx, MergeAccept{ProposalID: pm.ProposalID, Caller: cy.ID, Digest: plan.Digest, Now: now}); err != nil {
		t.Fatal(err)
	}
	check(db, cy.ID, "after its tree's owner merged into another member")
}
