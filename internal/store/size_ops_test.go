package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func sizeOpFor(run *domain.Run, at time.Time) *SizeOp {
	return &SizeOp{RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "base", FromMemory: 16 << 30,
		ToSize: "mem-32", ToMemory: 32 << 30, ByAgent: true, Reason: "the build was killed for memory", CreatedAt: at}
}

func TestASessionHasOneOpenSizeOperation(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	other := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)

	if _, err := db.OpenSizeOp(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open operation of a session with none = %v, want not found", err)
	}
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateSizeOp(ctx, sizeOpFor(run, at.Add(time.Second))); !errors.Is(err, ErrConflict) {
		t.Fatalf("a second open operation = %v, want a conflict", err)
	}
	if err := db.CreateSizeOp(ctx, sizeOpFor(other, at)); err != nil {
		t.Fatalf("another session's operation: %v", err)
	}
	got, err := db.OpenSizeOp(ctx, run.ID)
	if err != nil || got.ID != op.ID || got.State != SizeOpPending || got.FromSize != "base" || got.ToMemory != 32<<30 || !got.ByAgent ||
		got.Reason != op.Reason || !got.CreatedAt.Equal(at) || got.EndedAt != nil {
		t.Fatalf("open operation = %+v, %v; want the one recorded, pending", got, err)
	}
	if open, err := db.OpenSizeOps(ctx); err != nil || len(open) != 2 {
		t.Fatalf("open operations = %+v, %v; want both sessions'", open, err)
	}

	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpDropped, "a person wrote first", at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = db.CreateSizeOp(ctx, sizeOpFor(run, at.Add(2*time.Minute))); err != nil {
		t.Fatalf("a new operation after the first ended: %v", err)
	}
	if since, err := db.SizeOpsSince(ctx, run.ID, at); err != nil || len(since) != 2 || since[0].State != SizeOpDropped || since[1].State != SizeOpPending {
		t.Fatalf("operations since the first = %+v, %v; want the dropped one, then the pending one", since, err)
	}
	if since, err := db.SizeOpsSince(ctx, run.ID, at.Add(time.Minute)); err != nil || len(since) != 1 {
		t.Fatalf("operations since a later time = %+v, %v; want one", since, err)
	}
}

func TestASizeOperationRejectsWhatItCannotRecover(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	for name, mutate := range map[string]func(*SizeOp){
		"no old size":        func(op *SizeOp) { op.FromSize = "" },
		"no old memory":      func(op *SizeOp) { op.FromMemory = 0 },
		"no requested size":  func(op *SizeOp) { op.ToSize, op.ToMemory = "", 0 },
		"the same size":      func(op *SizeOp) { op.ToSize = op.FromSize },
		"no asker":           func(op *SizeOp) { op.ByAgent = false },
		"agent and a member": func(op *SizeOp) { op.AskedBy = member.ID },
	} {
		op := sizeOpFor(run, at)
		mutate(op)
		if err := db.CreateSizeOp(ctx, op); err == nil {
			t.Errorf("%s: recorded %+v", name, op)
		}
	}
	if open, err := db.OpenSizeOps(ctx); err != nil || len(open) != 0 {
		t.Fatalf("open operations = %+v, %v; want none", open, err)
	}
}

func TestEachStepOfASizeOperationIsTakenOnce(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	stopping, err := db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at.Add(time.Second))
	if err != nil || stopping.State != SizeOpStopping || stopping.EndedAt != nil || !stopping.UpdatedAt.Equal(at.Add(time.Second)) {
		t.Fatalf("stopping = %+v, %v", stopping, err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at.Add(2*time.Second)); !errors.Is(err, ErrConflict) {
		t.Fatalf("the same step again = %v, want a conflict", err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpDropped, "", at.Add(2*time.Second)); !errors.Is(err, ErrConflict) {
		t.Fatalf("a drop after the stop was recorded = %v, want a conflict", err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpStopping, SizeOpStarting, "", at.Add(3*time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.HeldSizeOp(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("size while the operation runs = %v, want the launch size", err)
	}
	done, err := db.AdvanceSizeOp(ctx, op.ID, SizeOpStarting, SizeOpDone, "", at.Add(4*time.Second))
	if err != nil || done.EndedAt == nil || !done.EndedAt.Equal(at.Add(4*time.Second)) {
		t.Fatalf("done = %+v, %v", done, err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpDone, SizeOpUndone, "", at.Add(5*time.Second)); err == nil {
		t.Fatal("an ended operation moved again")
	}
	if _, err = db.OpenSizeOp(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("open operation after it ended = %v, want not found", err)
	}

	held, err := db.HeldSizeOp(ctx, run.ID)
	if err != nil || held.ToSize != "mem-32" || held.ToMemory != 32<<30 {
		t.Fatalf("size after the operation = %+v, %v; want mem-32", held, err)
	}
	if err = db.ReleaseRunSize(ctx, run.ID, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.HeldSizeOp(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("size after its sandbox ended = %v, want the launch size", err)
	}
}

func TestAnUndoneSizeOperationLeavesTheOldSize(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	for i, step := range [][2]SizeOpState{{SizeOpPending, SizeOpStopping}, {SizeOpStopping, SizeOpStarting}, {SizeOpStarting, SizeOpReverting}, {SizeOpReverting, SizeOpUndone}} {
		if _, err := db.AdvanceSizeOp(ctx, op.ID, step[0], step[1], "the start at mem-32 failed", at.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatalf("%s to %s: %v", step[0], step[1], err)
		}
	}
	if _, err := db.HeldSizeOp(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("size after an undone operation = %v, want the launch size", err)
	}
	since, err := db.SizeOpsSince(ctx, run.ID, at)
	if err != nil || len(since) != 1 || since[0].State != SizeOpUndone || since[0].Detail != "the start at mem-32 failed" || since[0].EndedAt == nil {
		t.Fatalf("operations = %+v, %v; want one undone with its reason", since, err)
	}
}

func TestAnAnswerToASizeOperationReplacesTheMembersEarlierOne(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	if got, err := db.SizeConsents(ctx, op.ID); err != nil || len(got) != 0 {
		t.Fatalf("answers before any = %+v, %v", got, err)
	}
	if err := db.SetSizeConsent(ctx, op.ID, member.ID, false, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSizeConsent(ctx, op.ID, member.ID, true, at.Add(40*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := db.SizeConsents(ctx, op.ID)
	if err != nil || len(got) != 1 || !got[member.ID].Allow || !got[member.ID].At.Equal(at.Add(40*time.Minute)) {
		t.Fatalf("answers = %+v, %v; want the member's later Allow", got, err)
	}
	if err = db.SetSizeConsent(ctx, "szo-absent", member.ID, true, at); err == nil {
		t.Fatal("an answer to an operation that does not exist was recorded")
	}
}

func TestAskingAgainAboutASizeOperationDropsTheEarlierAnswers(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := db.AskSizeOp(ctx, op.ID, "first card", at); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSizeConsent(ctx, op.ID, member.ID, true, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	again := at.Add(2 * time.Minute)
	if err := db.AskSizeOp(ctx, op.ID, "second card", again); err != nil {
		t.Fatal(err)
	}
	got, err := db.OpenSizeOp(ctx, run.ID)
	if err != nil || got.Card != "second card" || got.AskedAt == nil || !got.AskedAt.Equal(again) {
		t.Fatalf("asked again: %+v, %v", got, err)
	}
	if answers, err := db.SizeConsents(ctx, op.ID); err != nil || len(answers) != 0 {
		t.Fatalf("answers to the earlier card: %v, %v", answers, err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", again); err != nil {
		t.Fatal(err)
	}
	if err = db.AskSizeOp(ctx, op.ID, "third card", again); !errors.Is(err, ErrConflict) {
		t.Fatalf("asking about an operation that is stopping = %v, want a conflict", err)
	}
}
