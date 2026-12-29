package grant

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/store/storetest"
)

// A session its owner received by handoff, a hand-back to its launcher
// included, gets no grant's pass until the owner adopts it.
func TestReceivedSessionNeedsAdopt(t *testing.T) {
	t.Parallel()
	db, err := storetest.Open(filepath.Join(t.TempDir(), "cloudfield.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ctx := context.Background()
	ws := &domain.Workspace{Name: "proj"}
	if err = db.CreateWorkspace(ctx, ws); err != nil {
		t.Fatal(err)
	}
	var members []*domain.Member
	for _, name := range []string{"ada", "bob"} {
		m := &domain.Member{DisplayName: name, TailnetLogin: name + "@example.com", Color: "#e6194b", Role: domain.RoleCollaborator}
		if err = db.CreateMember(ctx, m); err != nil {
			t.Fatal(err)
		}
		if _, err = db.SetGrant(ctx, store.GrantChange{Member: m.ID, Workspace: ws.ID,
			Capabilities: []store.GrantCapability{store.CapAnswerQuestions}, Writer: store.GrantWriter{By: m.ID, Via: "dashboard"}}); err != nil {
			t.Fatal(err)
		}
		members = append(members, m)
	}
	ada, bob := members[0].ID, members[1].ID
	run := &domain.Run{WorkspaceID: ws.ID, MemberID: ada, Task: "fix the auth bug", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	q := &store.Question{RunID: run.ID, WorkspaceID: ws.ID, OwnerMemberID: ada, IdempotencyKey: "q", Source: store.QuestionFromAsk, Text: "Ship it?",
		Options: []store.QuestionOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}}}
	if _, err = db.CreateQuestion(ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	d := &Decider{Store: db, QuestionScopes: questionScopes, Now: time.Now}
	decideOn := func(q *store.Question, step string, member domain.MemberID, want Kind) {
		t.Helper()
		got, derr := d.Decide(ctx, Call{Origin: Origin{Name: "person", Running: true}, Member: member, Method: protocol.MethodQuestionAnswer,
			Params: []byte(`{"question_id":"` + q.ID + `","option_id":"yes"}`), Confirmed: true})
		if derr != nil {
			t.Fatalf("%s: %v", step, derr)
		}
		if got.Kind != want {
			t.Fatalf("%s: decision %v (%s); want %v", step, got.Kind, got.Reason, want)
		}
	}
	decide := func(step string, member domain.MemberID, want Kind) { t.Helper(); decideOn(q, step, member, want) }
	decide("ada launched it", ada, Pass)
	if err = db.TransferRun(ctx, run.ID, bob); err != nil {
		t.Fatal(err)
	}
	decide("bob received it", bob, Rules)
	if err = db.AdoptRun(ctx, run.ID, bob); err != nil {
		t.Fatal(err)
	}
	decide("bob adopted it", bob, Pass)
	if err = db.TransferRun(ctx, run.ID, ada); err != nil {
		t.Fatal(err)
	}
	decide("handed back to ada", ada, Rules)
	reserved, _, err := db.ReserveChild(ctx, &domain.ChildReservation{ParentRunID: run.ID, RootRunID: run.ID, TreeKey: string(run.ID), WorkspaceID: ws.ID,
		OwnerID: ada, AccountID: ada, Harness: "claude", Mode: domain.LaunchACP, Purpose: "write the test", Task: "write the test", IdempotencyKey: "k", RequestHash: "h"})
	if err != nil {
		t.Fatal(err)
	}
	child := &domain.Run{ID: reserved.RunID, WorkspaceID: ws.ID, MemberID: ada, Task: "write the test", Harness: "claude", Mode: domain.LaunchACP, Status: domain.RunRunning}
	if err = db.CreateRunWithID(ctx, child); err != nil {
		t.Fatal(err)
	}
	cq := &store.Question{RunID: child.ID, WorkspaceID: ws.ID, OwnerMemberID: ada, IdempotencyKey: "cq", Source: store.QuestionFromAsk, Text: "Ship it?",
		Options: []store.QuestionOption{{ID: "yes", Label: "Yes"}, {ID: "no", Label: "No"}}}
	if _, err = db.CreateQuestion(ctx, cq, 0); err != nil {
		t.Fatal(err)
	}
	decideOn(cq, "a subsession of the unadopted session", ada, Rules)
	if err = db.AdoptRun(ctx, run.ID, ada); err != nil {
		t.Fatal(err)
	}
	decide("ada adopted it", ada, Pass)
	decideOn(cq, "a subsession of the adopted session", ada, Pass)
	if err = db.TransferRun(ctx, run.ID, bob); err != nil {
		t.Fatal(err)
	}
	decideOn(cq, "ada's subsession after its parent went to bob", ada, Pass)
}
