package store

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func TestRunHoldsCommitWithTheirAudit(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	created := &domain.Run{WorkspaceID: mustCreateWorkspace(t, db).ID, MemberID: mustCreateMember(t, db).ID, Mode: domain.LaunchTUI, Status: domain.RunQueued}
	if err := db.CreateRun(ctx, created); err != nil {
		t.Fatal(err)
	}
	run := created.ID
	at := time.Unix(100, 0).UTC()
	audit := func(method string) *AuditEntry {
		return &AuditEntry{At: at, Via: "operator", Method: method, Target: string(run), Security: true}
	}
	if err := db.HoldRun(ctx, RunHold{Run: "run_missing", Source: HoldProvider, Reason: "r", At: at}, audit("operator.hold")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hold of a missing session: %v", err)
	}
	if err := db.HoldRun(ctx, RunHold{Run: run, Source: "other", Reason: "r", At: at}, audit("operator.hold")); err == nil {
		t.Fatal("stored a hold with an unknown source")
	}
	spare := &domain.Run{WorkspaceID: created.WorkspaceID, MemberID: created.MemberID, Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunQueued, Spare: true}
	if err := db.CreateRun(ctx, spare); err != nil {
		t.Fatal(err)
	}
	if err := db.HoldRun(ctx, RunHold{Run: spare.ID, Source: HoldProvider, Reason: "r", At: at}, audit("operator.hold")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("hold of a spare session: %v", err)
	}
	if stored, err := db.RunHolds(ctx); err != nil || len(stored) != 0 {
		t.Fatalf("holds after refused ones: %+v, %v", stored, err)
	}
	if entries, err := db.ListAudit(ctx, AuditQuery{Method: "operator.hold", Limit: 10}); err != nil || len(entries) != 0 {
		t.Fatalf("audit of refused holds: %v, %v", entries, err)
	}
	if err := db.HoldRun(ctx, RunHold{Run: run, Source: HoldDetector, Reason: "first", At: at}, audit("operator.hold")); err != nil {
		t.Fatal(err)
	}
	second := audit("operator.hold")
	if err := db.HoldRun(ctx, RunHold{Run: run, Source: HoldProvider, Reason: "second", At: at.Add(time.Second), Froze: true}, second); err != nil {
		t.Fatal(err)
	}
	holds, err := db.RunHolds(ctx)
	if err != nil || len(holds) != 1 || second.Seq == 0 ||
		holds[0] != (RunHold{Run: run, Source: HoldProvider, Reason: "second", At: at.Add(time.Second), Froze: true, Rev: second.Seq}) {
		t.Fatalf("holds: %+v, %v", holds, err)
	}
	if err = db.ReleaseRunHold(ctx, run, audit("operator.release")); err != nil {
		t.Fatal(err)
	}
	if err = db.ReleaseRunHold(ctx, run, audit("operator.release")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second release: %v", err)
	}
	if holds, err = db.RunHolds(ctx); err != nil || len(holds) != 0 {
		t.Fatalf("holds after the release: %+v, %v", holds, err)
	}
	for method, want := range map[string]int{"operator.hold": 2, "operator.release": 1} {
		if entries, err := db.ListAudit(ctx, AuditQuery{Method: method, Limit: 10}); err != nil || len(entries) != want {
			t.Fatalf("%s audit: %d entries, %v; want %d", method, len(entries), err, want)
		}
	}
}
