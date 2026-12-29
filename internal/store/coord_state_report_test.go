package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// Widening the receipt table for answered keeps every v84 receipt, applied
// or not, so a reused key still conflicts after the upgrade.
func TestCoordStateReportsMigrationFromV84(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cloudfield.db")
	raw := openLegacy(t, path, 84)
	if _, execErr := raw.Exec(`
		INSERT INTO members (id, display_name, public_key, color, role, created_at)
			VALUES ('m1', 'Ada', ?, '#e6194b', 'admin', 1);
		INSERT INTO workspaces (id, name, created_at, environment, base_branch, steer_others, origin)
			VALUES ('w1', 'proj', 1, '{}', 'main', '', '');
		INSERT INTO runs (id, workspace_id, member_id, task, harness, mode, status, branch, worktree, created_at)
			VALUES ('r1', 'w1', 'm1', 'a', 'claude', 'acp', 'running', 'b', 'w', 1);
		INSERT INTO coord_state_reports (run_id, idempotency_key, outcome, waiting_for, summary, created_at, applied_at)
			VALUES ('r1', 'wait-1', 'waiting', 'ci', 'CI on PR 12', 5, 6),
			       ('r1', 'ask-1', 'needs-input', '', 'which region?', 7, NULL);
	`, testKey(t, "")); execErr != nil {
		t.Fatalf("seed rows: %v", execErr)
	}
	if closeErr := raw.Close(); closeErr != nil {
		t.Fatalf("close raw: %v", closeErr)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatalf("Open (coord state reports migration): %v", err)
	}
	defer func() { _ = db.Close() }()
	ctx := context.Background()
	var applied sql.NullInt64
	if err := db.db.QueryRowContext(ctx, `SELECT applied_at FROM coord_state_reports WHERE run_id = 'r1' AND idempotency_key = 'wait-1'`).Scan(&applied); err != nil || applied.Int64 != 6 {
		t.Fatalf("migrated applied_at = %+v, %v; want 6", applied, err)
	}
	retry := &CoordStateReport{RunID: "r1", IdempotencyKey: "wait-1", Outcome: "waiting", WaitingFor: "ci", Summary: "CI on PR 12"}
	if created, err := db.RecordCoordStateReport(ctx, retry); err != nil || created {
		t.Fatalf("retry of a migrated receipt = %v, %v; want the existing receipt", created, err)
	}
	reused := &CoordStateReport{RunID: "r1", IdempotencyKey: "ask-1", Outcome: "answered", Summary: "replied"}
	if _, err := db.RecordCoordStateReport(ctx, reused); !errors.Is(err, ErrCoordReportIdempotencyConflict) {
		t.Fatalf("reused migrated key = %v, want ErrCoordReportIdempotencyConflict", err)
	}
	answered := &CoordStateReport{RunID: "r1", IdempotencyKey: "answered-1", Outcome: "answered", Summary: "replied"}
	if created, err := db.RecordCoordStateReport(ctx, answered); err != nil || !created {
		t.Fatalf("answered receipt = %v, %v; want a new receipt", created, err)
	}
}

// The latest of a run's outcome reports and state receipts is its last
// report; a released receipt never took effect and does not count.
func TestLastCoordReportAt(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	run := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	if last, err := db.LastCoordReportAt(ctx, run.ID); err != nil || !last.IsZero() {
		t.Fatalf("LastCoordReportAt before any report = %v, %v; want zero", last, err)
	}
	base := time.Now().UTC().Truncate(time.Second)
	blocked := &CoordReport{WorkspaceID: w.ID, RunID: run.ID, Outcome: CoordOutcomeBlocked, Summary: "stuck", IdempotencyKey: "blocked-1", CreatedAt: base}
	if _, err := db.ReserveCoordReport(ctx, blocked); err != nil {
		t.Fatalf("ReserveCoordReport: %v", err)
	}
	waiting := &CoordStateReport{RunID: run.ID, IdempotencyKey: "wait-1", Outcome: "waiting", Summary: "CI", CreatedAt: base.Add(time.Minute)}
	if _, err := db.RecordCoordStateReport(ctx, waiting); err != nil {
		t.Fatalf("RecordCoordStateReport: %v", err)
	}
	if last, err := db.LastCoordReportAt(ctx, run.ID); err != nil || !last.Equal(waiting.CreatedAt) {
		t.Fatalf("LastCoordReportAt = %v, %v; want the waiting receipt's %v", last, err, waiting.CreatedAt)
	}
	refused := &CoordStateReport{RunID: run.ID, IdempotencyKey: "answered-1", Outcome: "answered", Summary: "replied", CreatedAt: base.Add(2 * time.Minute)}
	if _, err := db.RecordCoordStateReport(ctx, refused); err != nil {
		t.Fatalf("RecordCoordStateReport: %v", err)
	}
	if err := db.ReleaseCoordStateReport(ctx, run.ID, refused.IdempotencyKey); err != nil {
		t.Fatalf("ReleaseCoordStateReport: %v", err)
	}
	if last, err := db.LastCoordReportAt(ctx, run.ID); err != nil || !last.Equal(waiting.CreatedAt) {
		t.Fatalf("LastCoordReportAt after a released receipt = %v, %v; want %v", last, err, waiting.CreatedAt)
	}
}

// A report is handed on when its parent's inbox returns the message that
// carries it, and a later report starts unread.
func TestReportHandedAt(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	parent := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	child := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	handed := func() time.Time {
		t.Helper()
		delivery, err := db.ReportDelivery(ctx, child.ID, parent.ID)
		if err != nil {
			t.Fatalf("ReportDelivery: %v", err)
		}
		return delivery.HandedAt
	}
	report := func(key string, at time.Time) {
		t.Helper()
		r := &CoordReport{WorkspaceID: w.ID, RunID: child.ID, Outcome: CoordOutcomeSuccess, Summary: "done", IdempotencyKey: key, CreatedAt: at}
		if err := db.AppendCoordReport(ctx, r); err != nil {
			t.Fatalf("AppendCoordReport: %v", err)
		}
		mail := &RunMessage{WorkspaceID: w.ID, FromRun: child.ID, ToRun: parent.ID, Body: "done", CorrelationID: r.ID, IdempotencyKey: "mail-" + key}
		if err := db.AppendRunMessage(ctx, mail, 16); err != nil {
			t.Fatalf("AppendRunMessage: %v", err)
		}
	}
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	if at := handed(); !at.IsZero() {
		t.Fatalf("before any report it was handed on at %v, want never", at)
	}
	report("first", base)
	if at := handed(); !at.IsZero() {
		t.Fatalf("an unread report was handed on at %v, want never", at)
	}
	if _, _, _, err := db.DeliverRunMessages(ctx, parent.ID, "", 10); err != nil {
		t.Fatalf("DeliverRunMessages: %v", err)
	}
	if at := handed(); at.Before(base) {
		t.Fatalf("a read report was handed on at %v, want a time since %v", at, base)
	}
	report("second", base.Add(time.Minute))
	if at := handed(); !at.IsZero() {
		t.Fatalf("a later, unread report was handed on at %v, want never", at)
	}
}

func TestReportFollowUp(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	w := mustCreateWorkspace(t, db)
	m := mustCreateMember(t, db)
	parent := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	child := mustCreateRun(t, db, w.ID, m.ID, domain.RunRunning)
	followUp := func() (time.Time, bool) {
		t.Helper()
		delivery, err := db.ReportDelivery(ctx, child.ID, parent.ID)
		if err != nil {
			t.Fatalf("ReportDelivery: %v", err)
		}
		return delivery.ReportedAt, delivery.FollowUp
	}
	send := func(from, to domain.RunID, key string, at time.Time) {
		t.Helper()
		mail := &RunMessage{WorkspaceID: w.ID, FromRun: from, ToRun: to, Body: "text", IdempotencyKey: key, CreatedAt: at}
		if err := db.AppendRunMessage(ctx, mail, 16); err != nil {
			t.Fatalf("AppendRunMessage: %v", err)
		}
	}
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	send(parent.ID, child.ID, "before", base.Add(-time.Minute))
	if at, mail := followUp(); !at.IsZero() || mail {
		t.Fatalf("before any report: reported at %v, mail since %v; want neither", at, mail)
	}
	report := &CoordReport{WorkspaceID: w.ID, RunID: child.ID, Outcome: CoordOutcomeFailure, Summary: "failed", IdempotencyKey: "first", CreatedAt: base}
	if err := db.AppendCoordReport(ctx, report); err != nil {
		t.Fatalf("AppendCoordReport: %v", err)
	}
	send(child.ID, parent.ID, "to-parent", base.Add(time.Second))
	if at, mail := followUp(); !at.Equal(base) || mail {
		t.Fatalf("after its report: reported at %v, mail since %v; want %v and none", at, mail, base)
	}
	send(parent.ID, child.ID, "after", base.Add(time.Minute))
	if at, mail := followUp(); !at.Equal(base) || !mail {
		t.Fatalf("after a message for it: reported at %v, mail since %v; want %v and mail", at, mail, base)
	}
}
