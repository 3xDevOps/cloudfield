package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestCarryProposals(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	owner := mustCreateMember(t, db)
	other := mustCreateTeammate(t, db)
	at := time.Unix(1_800_000_000, 0)
	day := 24 * time.Hour

	unbounded := CarryProposalBounds{DaySince: at.Add(100 * day), PerDay: 1, QuietSince: at.Add(100 * day)}
	insert := func(t *testing.T, p CarryProposal) *CarryProposal {
		t.Helper()
		if wrote, err := db.InsertCarryProposal(ctx, &p, unbounded); err != nil || !wrote {
			t.Fatalf("insert %s: %v %v", p.Key, wrote, err)
		}
		return &p
	}

	p := insert(t, CarryProposal{MemberID: owner.ID, Key: "agreement:run-a", Effect: CarryEffectCarryTree, EffectRef: "run-a",
		BesideKey: "question:q1", Streak: 5, CreatedAt: at})
	if !strings.HasPrefix(p.ID, "cpr-") || p.State != ProposalShown || p.Version != 1 {
		t.Fatalf("inserted %+v", p)
	}

	t.Run("one open proposal a key", func(t *testing.T) {
		dup := CarryProposal{MemberID: owner.ID, Key: "agreement:run-a", Effect: CarryEffectCarryTree, EffectRef: "run-a",
			BesideKey: "question:q2", Streak: 6, CreatedAt: at}
		if _, err := db.InsertCarryProposal(ctx, &dup, unbounded); !errors.Is(err, ErrConflict) {
			t.Fatalf("second open proposal: %v", err)
		}
		insert(t, CarryProposal{MemberID: other.ID, Key: "agreement:run-a", Effect: CarryEffectCarryTree, EffectRef: "run-a",
			BesideKey: "question:q2", Streak: 5, CreatedAt: at})
		open, err := db.OpenCarryProposal(ctx, owner.ID, "agreement:run-a")
		if err != nil || open.ID != p.ID || open.BesideKey != "question:q1" || !open.CreatedAt.Equal(at) {
			t.Fatalf("open: %+v err %v", open, err)
		}
		if _, err = db.OpenCarryProposal(ctx, owner.ID, "agreement:run-b"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("no open proposal: %v", err)
		}
	})

	t.Run("answer with a version check", func(t *testing.T) {
		if _, err := db.AnswerCarryProposal(ctx, CarryProposalAnswer{Member: other.ID, ID: p.ID, To: ProposalAccepted,
			Device: "dev-1", Version: 1, At: at}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another member's proposal: %v", err)
		}
		cur, err := db.AnswerCarryProposal(ctx, CarryProposalAnswer{Member: owner.ID, ID: p.ID, To: ProposalKeptAsking,
			Device: "dev-1", Version: 2, At: at})
		if !errors.Is(err, ErrConflict) || cur == nil || cur.State != ProposalShown || cur.Version != 1 {
			t.Fatalf("stale version: %+v err %v", cur, err)
		}
		got, err := db.AnswerCarryProposal(ctx, CarryProposalAnswer{Member: owner.ID, ID: p.ID, To: ProposalKeptAsking,
			Device: "dev-1", Version: 1, At: at.Add(time.Hour)})
		if err != nil || got.State != ProposalKeptAsking || got.Version != 2 || got.AnsweredDevice != "dev-1" ||
			!got.AnsweredAt.Equal(at.Add(time.Hour)) {
			t.Fatalf("kept asking: %+v err %v", got, err)
		}
		cur, err = db.AnswerCarryProposal(ctx, CarryProposalAnswer{Member: owner.ID, ID: p.ID, To: ProposalAccepted,
			Device: "dev-1", Version: 2, At: at})
		if !errors.Is(err, ErrConflict) || cur == nil || cur.State != ProposalKeptAsking {
			t.Fatalf("answered twice: %+v err %v", cur, err)
		}
		if _, err = db.AnswerCarryProposal(ctx, CarryProposalAnswer{Member: owner.ID, ID: p.ID, To: ProposalShown,
			Version: 2, At: at}); err == nil {
			t.Fatal("moved back to shown")
		}
		if _, err = db.OpenCarryProposal(ctx, owner.ID, "agreement:run-a"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("answered proposal still open: %v", err)
		}
	})

	t.Run("kept asking and the last proposal within 30 days", func(t *testing.T) {
		since := at.Add(-30 * day)
		kept, err := lastKeptAsking(ctx, db.db, owner.ID, "agreement:run-a", since)
		if err != nil || kept.ID != p.ID {
			t.Fatalf("kept asking: %+v err %v", kept, err)
		}
		if _, err = lastKeptAsking(ctx, db.db, owner.ID, "agreement:run-a", at.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("kept asking before the window: %v", err)
		}
		if _, err = lastKeptAsking(ctx, db.db, other.ID, "agreement:run-a", since); !errors.Is(err, ErrNotFound) {
			t.Fatalf("another member's kept asking: %v", err)
		}
		late := insert(t, CarryProposal{MemberID: owner.ID, Key: "rule:rul-1", Effect: CarryEffectRuleOff, EffectRef: "rul-1",
			BesideKey: "card-1", Streak: 5, CreatedAt: at.Add(3 * day)})
		last, err := lastCarryProposal(ctx, db.db, owner.ID, "rule:rul-1", since)
		if err != nil || last.ID != late.ID || last.Effect != CarryEffectRuleOff {
			t.Fatalf("last: %+v err %v", last, err)
		}
		if _, err = lastCarryProposal(ctx, db.db, owner.ID, "rule:rul-1", at.Add(4*day)); !errors.Is(err, ErrNotFound) {
			t.Fatalf("last before the window: %v", err)
		}
	})

	t.Run("a member's proposals in a day, withdrawn ones too", func(t *testing.T) {
		w := insert(t, CarryProposal{MemberID: owner.ID, Key: "tree:run-c", Effect: CarryEffectCarryTree, EffectRef: "run-c",
			BesideKey: "card-2", Streak: 5, CreatedAt: at.Add(3*day + time.Hour)})
		if _, err := db.AnswerCarryProposal(ctx, CarryProposalAnswer{Member: owner.ID, ID: w.ID, To: ProposalWithdrawn,
			Version: 1, At: at.Add(3*day + 2*time.Hour)}); err != nil {
			t.Fatal(err)
		}
		n, err := carryProposalsSince(ctx, db.db, owner.ID, at.Add(3*day))
		if err != nil || n != 2 {
			t.Fatalf("proposals in the day: %d err %v", n, err)
		}
		n, err = carryProposalsSince(ctx, db.db, other.ID, at.Add(-day))
		if err != nil || n != 1 {
			t.Fatalf("other member's proposals: %d err %v", n, err)
		}
	})
}
