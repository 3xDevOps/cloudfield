package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

// The write that ends a finished subsession is refused by anything that
// changed since its work was proven, and leaves it as it was.
func TestAFinishedSubsessionEndsOnlyWhileNothingAsksForIt(t *testing.T) {
	type family struct{ parent, child, peer domain.RunID }
	mail := func(from, to func(family) domain.RunID, kind RunMessageKind, key string, quiet bool) func(*testing.T, *DB, family, domain.WorkspaceID) {
		return func(t *testing.T, db *DB, f family, ws domain.WorkspaceID) {
			t.Helper()
			if err := db.AppendRunMessage(context.Background(), &RunMessage{WorkspaceID: ws, FromRun: from(f), ToRun: to(f), Kind: kind, Body: "x", IdempotencyKey: key, Quiet: quiet}, 16); err != nil {
				t.Fatal(err)
			}
		}
	}
	parent := func(f family) domain.RunID { return f.parent }
	child := func(f family) domain.RunID { return f.child }
	peer := func(f family) domain.RunID { return f.peer }
	exec := func(query string) func(*testing.T, *DB, family, domain.WorkspaceID) {
		return func(t *testing.T, db *DB, f family, _ domain.WorkspaceID) {
			t.Helper()
			if _, err := db.db.ExecContext(context.Background(), query, f.child); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, tc := range []struct {
		name   string
		change func(*testing.T, *DB, family, domain.WorkspaceID)
		ends   bool
	}{
		{"nothing", func(*testing.T, *DB, family, domain.WorkspaceID) {}, true},
		{"a peer's note", mail(peer, child, RunMessageKindMessage, "note", false), true},
		{"a quiet notice", mail(child, child, RunMessageKindMessage, "notice", true), true},
		{"its parent's message", mail(parent, child, RunMessageKindMessage, "more", false), false},
		{"a peer's question", mail(peer, child, RunMessageKindQuestion, "ask", false), false},
		{"a person's decision", mail(child, child, RunMessageKindMessage, domain.DecisionMailPrefix+"push", false), false},
		{"a handoff that detached it", exec(`UPDATE run_children SET detached = 1 WHERE run_id = ?`), false},
		{"a report set aside", exec(`UPDATE coord_reports SET superseded_at = 1 WHERE run_id = ?`), false},
		{"a protection", exec(`UPDATE runs SET protected = 1 WHERE id = ?`), false},
		{"an end", exec(`UPDATE runs SET status = 'abandoned' WHERE id = ?`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := openTestDB(t)
			m := mustCreateMember(t, db)
			w := mustCreateWorkspace(t, db)
			lead, other := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning), mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
			kid := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
			if _, _, err := db.ReserveChild(ctx, &domain.ChildReservation{RunID: kid.ID, ParentRunID: lead.ID, RootRunID: lead.ID, TreeKey: "t", WorkspaceID: w.ID,
				OwnerID: m.ID, AccountID: m.ID, Harness: "claude", Mode: domain.LaunchACP, Purpose: "p", Task: "t", IdempotencyKey: "k", RequestHash: "h"}); err != nil {
				t.Fatal(err)
			}
			if err := db.SetChildState(ctx, kid.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
				t.Fatal(err)
			}
			report := &CoordReport{WorkspaceID: w.ID, RunID: kid.ID, Outcome: CoordOutcomeSuccess, Summary: "done", IdempotencyKey: "done"}
			if err := db.AppendCoordReport(ctx, report); err != nil {
				t.Fatal(err)
			}
			if _, err := db.FinishRunReported(ctx, kid.ID, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
			tc.change(t, db, family{lead.ID, kid.ID, other.ID}, w.ID)
			before, err := db.GetRun(ctx, kid.ID)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.FinishRunReturned(ctx, kid.ID, report.ID, domain.ReportedSuccessReason, []domain.SavedCheckout{{Key: kid.ID, Workspace: w.ID, Commit: "c"}}, false, time.Now())
			after, getErr := db.GetRun(ctx, kid.ID)
			if getErr != nil {
				t.Fatal(getErr)
			}
			if tc.ends {
				if err != nil || after.Status != domain.RunCompleted {
					t.Fatalf("return = %v, status %s; want it ended", err, after.Status)
				}
				return
			}
			if !errors.Is(err, ErrConflict) || after.Status != before.Status || after.StatusSeq != before.StatusSeq {
				t.Fatalf("return = %v, status %s after %s; want a conflict that changes nothing", err, after.Status, before.Status)
			}
		})
	}
}

// A parent's success is one to review again when a result it waited for
// comes, once for each: not when a subsession that had reported before it
// ends, as a kept one does later.
func TestAParentsSuccessIsAnnouncedOnceForEachResult(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	m := mustCreateMember(t, db)
	w := mustCreateWorkspace(t, db)
	lead := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	child := func(key string) domain.RunID {
		t.Helper()
		kid := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
		if _, _, err := db.ReserveChild(ctx, &domain.ChildReservation{RunID: kid.ID, ParentRunID: lead.ID, RootRunID: lead.ID, TreeKey: "t", WorkspaceID: w.ID,
			OwnerID: m.ID, AccountID: m.ID, Harness: "claude", Mode: domain.LaunchACP, Purpose: key, Task: "t", IdempotencyKey: key, RequestHash: key}); err != nil {
			t.Fatal(err)
		}
		if err := db.SetChildState(ctx, kid.ID, domain.ChildStarted, "", domain.ChildQueued); err != nil {
			t.Fatal(err)
		}
		return kid.ID
	}
	report := func(run domain.RunID, outcome CoordOutcome) {
		t.Helper()
		if err := db.AppendCoordReport(ctx, &CoordReport{WorkspaceID: w.ID, RunID: run, Outcome: outcome, Summary: "done", IdempotencyKey: "done"}); err != nil {
			t.Fatal(err)
		}
		if outcome == CoordOutcomeSuccess {
			if _, err := db.FinishRunReported(ctx, run, domain.RunNeedsAttention, domain.ReportedSuccessReason, domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	end := func(run domain.RunID) {
		t.Helper()
		now := time.Now().UTC()
		if _, err := db.UpdateRunStatus(ctx, run, domain.RunCompleted, "", "", nil, &now); err != nil {
			t.Fatal(err)
		}
	}
	need := func() string {
		t.Helper()
		r, err := db.GetRun(ctx, lead.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r.NeedKey()
	}
	kept := child("kept")
	report(kept, CoordOutcomeSuccess)
	report(lead.ID, CoordOutcomeSuccess)
	first := need()
	end(kept)
	if got := need(); got != first {
		t.Fatalf("the end of a subsession that had reported announces the success again: %s, was %s", got, first)
	}
	last := first
	for _, outcome := range []CoordOutcome{CoordOutcomeSuccess, CoordOutcomeFailure} {
		late := child("late " + string(outcome))
		if got := need(); got != last {
			t.Fatalf("a start alone announces it: %s, was %s", got, last)
		}
		report(late, outcome)
		got := need()
		if got == last {
			t.Fatalf("the %s of a subsession started after the success announces nothing", outcome)
		}
		last = got
		end(late)
		if got = need(); got != last {
			t.Fatalf("its end announces the success a second time: %s, was %s", got, last)
		}
	}
	silent := child("silent")
	end(silent)
	if got := need(); got == last {
		t.Fatal("the end of a subsession that never reported announces nothing")
	}
}
