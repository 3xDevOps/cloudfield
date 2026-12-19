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
	if _, err = db.ReturnRunSize(ctx, run.ID, "szo-other", true, at.Add(time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("a return naming another operation = %v, want a conflict", err)
	}
	returned, err := db.ReturnRunSize(ctx, run.ID, op.ID, true, at.Add(time.Hour))
	if err != nil || returned == nil || returned.ReturnMemory != 16<<30 || returned.ReturnOwed || !returned.LineOwed || returned.ReleasedAt == nil {
		t.Fatalf("return at the sandbox's removal = %+v, %v; want the launch memory, nothing owed to a sandbox and the agent's line owed", returned, err)
	}
	if _, err = db.HeldSizeOp(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("size after its sandbox ended = %v, want the launch size", err)
	}
	if _, err = db.ReturnRunSize(ctx, run.ID, op.ID, true, at.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second return = %v, want nothing left to end", err)
	}
	lines, err := db.OwedSizeLines(ctx)
	if err != nil || len(lines) != 1 || lines[0].ID != op.ID {
		t.Fatalf("owed lines = %+v, %v; want the returned operation's", lines, err)
	}
	if err = db.MarkSizeLineTold(ctx, op.ID); err != nil {
		t.Fatal(err)
	}
	if lines, err = db.OwedSizeLines(ctx); err != nil || len(lines) != 0 {
		t.Fatalf("owed lines once told = %+v, %v", lines, err)
	}
}

// doneSizeOp takes run from one size to another through every step.
func doneSizeOp(t *testing.T, db *DB, op *SizeOp, at time.Time) {
	t.Helper()
	ctx := context.Background()
	op.CreatedAt = at
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	for i, step := range [][2]SizeOpState{{SizeOpPending, SizeOpStopping}, {SizeOpStopping, SizeOpStarting}, {SizeOpStarting, SizeOpDone}} {
		if _, err := db.AdvanceSizeOp(ctx, op.ID, step[0], step[1], "", at.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatalf("%s to %s: %v", step[0], step[1], err)
		}
	}
}

func TestAStopEndsOnlyAnAgentsSizeAndNeverUnderAPersonsNewerOne(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	agent := sizeOpFor(run, at)
	doneSizeOp(t, db, agent, at)
	person := &SizeOp{RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "mem-32", FromMemory: 32 << 30, ToSize: "mem-48", ToMemory: 48 << 30, AskedBy: member.ID}
	doneSizeOp(t, db, person, at.Add(time.Hour))

	if _, err := db.ReturnRunSize(ctx, run.ID, agent.ID, false, at.Add(2*time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("a stop that names the agent's older size = %v, want a conflict: a person chose since", err)
	}
	kept, err := db.ReturnRunSize(ctx, run.ID, person.ID, false, at.Add(2*time.Hour))
	if err != nil || kept != nil {
		t.Fatalf("a stop under a person's size = %+v, %v; want the size kept", kept, err)
	}
	if held, err := db.HeldSizeOp(ctx, run.ID); err != nil || held.ID != person.ID {
		t.Fatalf("size after the stop = %+v, %v; want the person's", held, err)
	}
	returned, err := db.ReturnRunSize(ctx, run.ID, person.ID, true, at.Add(3*time.Hour))
	if err != nil || returned == nil || returned.ID != person.ID || returned.ReturnMemory != 16<<30 || returned.LineOwed {
		t.Fatalf("return at removal = %+v, %v; want the person's size ended at the launch memory of the chain, with no line owed", returned, err)
	}
	if held, err := db.HeldSizeOps(ctx); err != nil || len(held) != 0 {
		t.Fatalf("held sizes after the removal = %+v, %v; want the whole chain ended", held, err)
	}

	second := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	taken := sizeOpFor(second, at)
	doneSizeOp(t, db, taken, at)
	stopped, err := db.ReturnRunSize(ctx, second.ID, taken.ID, false, at.Add(time.Hour))
	if err != nil || stopped == nil || !stopped.ReturnOwed || !stopped.LineOwed || stopped.ReturnMemory != 16<<30 {
		t.Fatalf("a stop under an agent's size = %+v, %v; want it ended, the sandbox's memory and the agent's line owed", stopped, err)
	}
	owed, err := db.OwedSizeReturn(ctx, second.ID)
	if err != nil || owed.ID != taken.ID {
		t.Fatalf("owed return = %+v, %v", owed, err)
	}
	if err = db.SettleSizeReturn(ctx, taken.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = db.OwedSizeReturn(ctx, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owed return once settled = %v", err)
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
	if err := db.SetSizeConsent(ctx, op.ID, 1, member.ID, true, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("an answer before anyone was asked = %v, want a conflict", err)
	}
	rev, err := db.AskSizeOp(ctx, op.ID, "card", at)
	if err != nil || rev != 1 {
		t.Fatalf("first ask = revision %d, %v", rev, err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, rev, member.ID, false, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, rev, member.ID, true, at.Add(20*time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err := db.SizeConsents(ctx, op.ID)
	if err != nil || len(got) != 1 || !got[member.ID].Allow || !got[member.ID].At.Equal(at.Add(20*time.Minute)) {
		t.Fatalf("answers = %+v, %v; want the member's later Allow", got, err)
	}
	if err = db.SetSizeConsent(ctx, "szo-absent", 1, member.ID, true, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("an answer to an operation that does not exist = %v, want a conflict", err)
	}
}

func TestAnAnswerToAnEarlierAskOfASizeOperationAllowsNothing(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	first, err := db.AskSizeOp(ctx, op.ID, "first card", at)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, first, member.ID, true, at.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	again := at.Add(2 * time.Minute)
	second, err := db.AskSizeOp(ctx, op.ID, "second card", again)
	if err != nil || second != first+1 {
		t.Fatalf("second ask = revision %d after %d, %v", second, first, err)
	}
	got, err := db.OpenSizeOp(ctx, run.ID)
	if err != nil || got.Card != "second card" || got.AskRev != second || got.AskedAt == nil || !got.AskedAt.Equal(again) {
		t.Fatalf("asked again: %+v, %v", got, err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, first, member.ID, true, again.Add(time.Second)); !errors.Is(err, ErrConflict) {
		t.Fatalf("an answer to the first card after the second was asked = %v, want a conflict", err)
	}
	if answers, err := db.SizeConsents(ctx, op.ID); err != nil || len(answers) != 0 {
		t.Fatalf("answers to the earlier card: %v, %v", answers, err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", again); err != nil {
		t.Fatal(err)
	}
	if _, err = db.AskSizeOp(ctx, op.ID, "third card", again); !errors.Is(err, ErrConflict) {
		t.Fatalf("asking about an operation that is stopping = %v, want a conflict", err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, second, member.ID, true, again); !errors.Is(err, ErrConflict) {
		t.Fatalf("an answer to an operation that is stopping = %v, want a conflict", err)
	}
}

func TestADeferredSizeOperationKeepsItsDeadlineUntilItsAgentIsTold(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	until := at.Add(31 * time.Minute)
	got, err := db.DeferSizeOp(ctx, op.ID, "not allowed for now", until, at.Add(time.Minute))
	if err != nil || got.State != SizeOpDropped || got.EndedAt == nil || got.DeferredUntil == nil || !got.DeferredUntil.Equal(until) {
		t.Fatalf("deferred: %+v, %v", got, err)
	}
	if _, err = db.DeferSizeOp(ctx, op.ID, "again", until, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("deferring an ended operation = %v, want a conflict", err)
	}
	since, err := db.SizeOpsSince(ctx, run.ID, at)
	if err != nil || len(since) != 1 || since[0].DeferredUntil == nil || !since[0].DeferredUntil.Equal(until) {
		t.Fatalf("read back: %+v, %v", since, err)
	}
	untold, err := db.UntoldDeferredSizeOps(ctx)
	if err != nil || len(untold) != 1 || untold[0].ID != op.ID {
		t.Fatalf("untold: %+v, %v", untold, err)
	}
	if err = db.MarkSizeOpTold(ctx, op.ID, at.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if untold, err = db.UntoldDeferredSizeOps(ctx); err != nil || len(untold) != 0 {
		t.Fatalf("untold after telling: %+v, %v", untold, err)
	}
}
