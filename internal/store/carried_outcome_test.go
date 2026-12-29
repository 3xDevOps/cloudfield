package store

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func sessionOutcomes(t *testing.T, db *DB, run domain.RunID) int {
	t.Helper()
	var n int
	if err := db.db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM knowledge_versions WHERE run_id = ?`, run).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestACarriedWritersReportWritesNoOutcome: a session recorded as a
// carried writer writes no outcome note or session outcome when it
// reports, after its tree is taken over too; an ordinary session's report
// writes its note.
func TestACarriedWritersReportWritesNoOutcome(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	ordinary := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	taken := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	mustSetCarried(t, db, ada.ID, taken.ID, CarriedCarried, 0)
	mustSetCarried(t, db, ada.ID, taken.ID, CarriedTakenOver, 1)
	for _, run := range []*domain.Run{ordinary, taken} {
		if err := db.AppendCoordReport(ctx, &CoordReport{WorkspaceID: ws.ID, RunID: run.ID, Outcome: CoordOutcomeSuccess,
			Summary: "Fixed the lease race", IdempotencyKey: "success-1"}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(outcomeNotes(t, db, ordinary.ID)); n != 1 {
		t.Fatalf("an ordinary session's report wrote %d outcome notes, want 1", n)
	}
	if n, k := len(outcomeNotes(t, db, taken.ID)), sessionOutcomes(t, db, taken.ID); n != 0 || k != 0 {
		t.Fatalf("a carried writer's report after its tree was taken over wrote %d outcome notes and %d session outcomes, want none", n, k)
	}
}

// TestAnOutcomeIsCheckedInTheTransactionThatWritesIt: an outcome note
// prepared while a session was ordinary is not written when its tree is
// carried before the report is finalized.
func TestAnOutcomeIsCheckedInTheTransactionThatWritesIt(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	db := openTestDB(t)
	ws := mustCreateWorkspace(t, db)
	ada := mustCreateMember(t, db)
	run := mustCreateRun(t, db, ws.ID, ada.ID, domain.RunRunning)
	report := &CoordReport{WorkspaceID: ws.ID, RunID: run.ID, Outcome: CoordOutcomeSuccess, Summary: "Fixed the lease race",
		IdempotencyKey: "success-1"}
	if _, err := db.ReserveCoordReport(ctx, report); err != nil {
		t.Fatal(err)
	}
	note, err := db.reportMemory(ctx, report)
	if err != nil || note == nil {
		t.Fatalf("outcome note of an ordinary session = %+v, %v; want one", note, err)
	}
	mustSetCarried(t, db, ada.ID, run.ID, CarriedCarried, 0)
	if ok, ferr := db.finalizeCoordReport(ctx, report, note); ferr != nil || !ok {
		t.Fatalf("finalize = %v, %v; want it finalized", ok, ferr)
	}
	if n, k := len(outcomeNotes(t, db, run.ID)), sessionOutcomes(t, db, run.ID); n != 0 || k != 0 || report.OutcomeNote != (OutcomeNote{}) {
		t.Fatalf("a report finalized after its tree was carried wrote %d outcome notes and %d session outcomes (%+v), want none",
			n, k, report.OutcomeNote)
	}
}
