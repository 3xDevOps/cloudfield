package store

import (
	"errors"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

func sizeOpFor(run *domain.Run, at time.Time) *SizeOp {
	return &SizeOp{RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "base", FromMemory: 16 << 30,
		ToSize: "mem-32", ToMemory: 32 << 30, ByAgent: true, Reason: "the build was killed for memory", CreatedAt: at}
}

func approveSizeOp(t *testing.T, db *DB, op *SizeOp, owner domain.MemberID) {
	t.Helper()
	ctx := t.Context()
	rev, err := db.AskSizeOp(ctx, op.ID, "Restart at "+op.ToSize, op.CreatedAt)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, rev, owner, true, op.CreatedAt); err != nil {
		t.Fatal(err)
	}
}

func TestSizeOpOnePendingPerSession(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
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
	open, err := db.OpenSizeOps(ctx)
	if err != nil || len(open) != 2 {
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
	if since, err := db.SizeOpsSince(ctx, run.ID, at.Add(time.Minute)); err != nil || len(since) != 2 {
		t.Fatalf("operations since the first ended = %+v, %v; want both", since, err)
	}
	if since, err := db.SizeOpsSince(ctx, run.ID, at.Add(time.Hour)); err != nil || len(since) != 1 || since[0].State != SizeOpPending {
		t.Fatalf("operations since a later time = %+v, %v; want the pending one", since, err)
	}
}

func TestSizeOpRejectsIncompleteRequest(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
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

func TestSizeOpSingleTransition(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	approveSizeOp(t, db, op, member.ID)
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
	done, err := db.CompleteSizeOp(ctx, op.ID, false, at.Add(4*time.Second))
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
	if _, err = db.ReturnRunSize(ctx, run.ID, "szo-other", true, false, at.Add(time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("a return naming another operation = %v, want a conflict", err)
	}
	returned, err := db.ReturnRunSize(ctx, run.ID, op.ID, true, false, at.Add(time.Hour))
	if err != nil || returned == nil || returned.ReturnMemory != 16<<30 || returned.ReturnOwed || !returned.LineOwed || returned.ReleasedAt == nil {
		t.Fatalf("return at the sandbox's removal = %+v, %v; want the launch memory, nothing owed to a sandbox and the agent's line owed", returned, err)
	}
	if _, err = db.HeldSizeOp(ctx, run.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("size after its sandbox ended = %v, want the launch size", err)
	}
	if _, err = db.ReturnRunSize(ctx, run.ID, op.ID, true, false, at.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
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
func doneSizeOp(t *testing.T, db *DB, op *SizeOp, owner domain.MemberID, at time.Time) {
	t.Helper()
	ctx := t.Context()
	op.CreatedAt = at
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	approveSizeOp(t, db, op, owner)
	for i, step := range [][2]SizeOpState{{SizeOpPending, SizeOpStopping}, {SizeOpStopping, SizeOpStarting}} {
		if _, err := db.AdvanceSizeOp(ctx, op.ID, step[0], step[1], "", at.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatalf("%s to %s: %v", step[0], step[1], err)
		}
	}
	if _, err := db.CompleteSizeOp(ctx, op.ID, false, at.Add(3*time.Second)); err != nil {
		t.Fatalf("starting to done: %v", err)
	}
}

func TestSizeOpRemovalDuringAChange(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	states := []SizeOpState{SizeOpPending, SizeOpStopping, SizeOpStarting, SizeOpReverting}
	for i, state := range states {
		run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
		op := sizeOpFor(run, at)
		if err := db.CreateSizeOp(ctx, op); err != nil {
			t.Fatal(err)
		}
		approveSizeOp(t, db, op, member.ID)
		for j := range i {
			if _, err := db.AdvanceSizeOp(ctx, op.ID, states[j], states[j+1], "", at); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := db.ReturnRunSize(ctx, run.ID, "", true, false, at); err != nil {
			t.Fatalf("remove while %s: %v", state, err)
		}
		want := SizeOpUndone
		if state == SizeOpPending {
			want = SizeOpDropped
		}
		ops, err := db.SizeOpsSince(ctx, run.ID, at)
		if err != nil || len(ops) != 1 || ops[0].State != want || ops[0].EndedAt == nil {
			t.Fatalf("remove while %s = %+v, %v, want %s", state, ops, err, want)
		}
		if err := db.CreateSizeOp(ctx, sizeOpFor(run, at)); err != nil {
			t.Fatalf("request after removal while %s: %v", state, err)
		}
	}
}

func TestSizeOpReturnAfterStopAndRemoval(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	agent := sizeOpFor(run, at)
	doneSizeOp(t, db, agent, member.ID, at)
	person := &SizeOp{RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "mem-32", FromMemory: 32 << 30, ToSize: "mem-48", ToMemory: 48 << 30, AskedBy: member.ID}
	// The clock moved back before the second request.
	doneSizeOp(t, db, person, member.ID, at.Add(-time.Minute))

	if _, err := db.ReturnRunSize(ctx, run.ID, agent.ID, false, false, at.Add(2*time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("a stop that names the agent's older size = %v, want a conflict: a person chose since", err)
	}
	kept, err := db.ReturnRunSize(ctx, run.ID, person.ID, false, false, at.Add(2*time.Hour))
	if err != nil || kept != nil {
		t.Fatalf("a stop under a person's size = %+v, %v; want the size kept", kept, err)
	}
	held, err := db.HeldSizeOp(ctx, run.ID)
	if err != nil || held.ID != person.ID || held.ReturnMemory != agent.FromMemory {
		t.Fatalf("size after the stop = %+v, %v; want the person's", held, err)
	}
	sizes, err := db.HeldSizeOps(ctx)
	if err != nil || len(sizes) != 1 || sizes[0].ID != person.ID || sizes[0].ToMemory != person.ToMemory {
		t.Fatalf("held sizes before removal = %+v, %v", sizes, err)
	}
	returned, err := db.ReturnRunSize(ctx, run.ID, person.ID, true, false, at.Add(3*time.Hour))
	if err != nil || returned == nil || returned.ID != person.ID || returned.ReturnMemory != 16<<30 || returned.LineOwed {
		t.Fatalf("return at removal = %+v, %v; want the person's size ended at the launch memory of the chain, with no line owed", returned, err)
	}
	all, err := db.HeldSizeOps(ctx)
	if err != nil || len(all) != 0 {
		t.Fatalf("held sizes after the removal = %+v, %v; want the whole chain ended", all, err)
	}

	second := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	taken := sizeOpFor(second, at)
	doneSizeOp(t, db, taken, member.ID, at)
	stopped, err := db.ReturnRunSize(ctx, second.ID, taken.ID, false, false, at.Add(time.Hour))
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
	taken = sizeOpFor(second, at)
	doneSizeOp(t, db, taken, member.ID, at.Add(90*time.Minute))
	if _, err = db.ReturnRunSize(ctx, second.ID, taken.ID, false, false, at.Add(100*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ReturnRunSize(ctx, second.ID, "", true, false, at.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err = db.OwedSizeReturn(ctx, second.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owed return after removal = %v, want none", err)
	}
}

func TestSizeOpRollback(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	approveSizeOp(t, db, op, member.ID)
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

func TestSizeConsentFirstAnswerWins(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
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
	if err = db.SetSizeConsent(ctx, op.ID, rev, member.ID, true, at.Add(20*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("second answer = %v, want conflict", err)
	}
	got, err := db.SizeConsents(ctx, op.ID)
	if err != nil || len(got) != 1 || got[member.ID].Allow || !got[member.ID].At.Equal(at.Add(time.Minute)) {
		t.Fatalf("answers = %+v, %v, want the original refusal", got, err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at.Add(21*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("stop after refusal = %v, want conflict", err)
	}
	if err = db.SetSizeConsent(ctx, "szo-absent", 1, member.ID, true, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("an answer to an operation that does not exist = %v, want a conflict", err)
	}
}

func TestSizeConsentFromAttachedMembers(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	owner, attached := mustCreateMember(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, owner.ID, domain.RunRunning)
	at := time.Now().UTC()
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	rev, err := db.AskSizeOp(ctx, op.ID, "card", at)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, rev, owner.ID, true, at); err != nil {
		t.Fatal(err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, rev, attached.ID, false, at); err != nil {
		t.Fatal(err)
	}
	if _, err = db.AskSizeOp(ctx, op.ID, "new terminal", at); !errors.Is(err, ErrConflict) {
		t.Errorf("ask after refusal = %v", err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at); !errors.Is(err, ErrConflict) {
		t.Errorf("stop after refusal = %v", err)
	}
}

func TestSizeConsentAppliesOnlyToCurrentCard(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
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
	answers, err := db.SizeConsents(ctx, op.ID)
	if err != nil || len(answers) != 0 {
		t.Fatalf("answers to the earlier card: %v, %v", answers, err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", again); !errors.Is(err, ErrConflict) {
		t.Fatalf("stop with an old answer = %v, want conflict", err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, second, member.ID, true, again); err != nil {
		t.Fatal(err)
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

func TestSizeOpDeferralNotice(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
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

// A size change reaches the usage ledger in the step that ends its
// operation as done, and the return to the launch size in the step that
// ends the size: once each, and never without the step.
func TestSizeUsageOncePerChange(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
	run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	if err := db.RecordSizeHeld(ctx, run.ID, "base", at); err != nil {
		t.Fatal(err)
	}
	op := sizeOpFor(run, at)
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompleteSizeOp(ctx, op.ID, true, at.Add(time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("a pending operation completed: %v", err)
	}
	approveSizeOp(t, db, op, member.ID)
	for i, step := range [][2]SizeOpState{{SizeOpPending, SizeOpStopping}, {SizeOpStopping, SizeOpStarting}} {
		if _, err := db.AdvanceSizeOp(ctx, op.ID, step[0], step[1], "", at.Add(time.Duration(i+1)*time.Second)); err != nil {
			t.Fatalf("%s to %s: %v", step[0], step[1], err)
		}
	}
	if _, err := db.AdvanceSizeOp(ctx, op.ID, SizeOpStarting, SizeOpDone, "", at.Add(time.Minute)); err == nil {
		t.Fatal("an operation ended as done without its ledger step")
	}
	changes := func() []sizeChange {
		var out []sizeChange
		for _, r := range readSizeUsage(t, db) {
			if r.Change != nil {
				out = append(out, *r.Change)
			}
		}
		return out
	}
	if got := changes(); len(got) != 0 {
		t.Fatalf("changes before the operation is done = %+v", got)
	}
	if _, err := db.CompleteSizeOp(ctx, op.ID, true, at.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.CompleteSizeOp(ctx, op.ID, true, at.Add(11*time.Minute)); !errors.Is(err, ErrConflict) {
		t.Fatalf("a done operation completed again: %v", err)
	}
	got := changes()
	if len(got) != 1 || got[0].Run != run.ID || got[0].From != "base" || got[0].To != "mem-32" || !got[0].At.Equal(at.Add(10*time.Minute)) {
		t.Fatalf("changes once done = %+v; want base to mem-32 once", got)
	}
	// A server restart that finds the VM holding its size adds nothing.
	if err := db.RecoverSizeUsage(ctx, map[domain.RunID]string{run.ID: "mem-32"}, at.Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got = changes(); len(got) != 1 {
		t.Fatalf("changes after a restart = %+v; want the one", got)
	}
	if _, err := db.ReturnRunSize(ctx, run.ID, op.ID, false, true, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ReturnRunSize(ctx, run.ID, op.ID, true, true, at.Add(2*time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a second return: %v", err)
	}
	if err := db.RecoverSizeUsage(ctx, map[domain.RunID]string{}, at.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	held := map[string]time.Duration{}
	for _, r := range readSizeUsage(t, db) {
		if r.Held != nil {
			held[r.Held.Size] += r.Held.End.Sub(r.Held.Start)
		}
	}
	if len(held) != 2 || held["base"] != 10*time.Minute || held["mem-32"] != 50*time.Minute {
		t.Fatalf("time held = %v; want 10m at base and 50m at mem-32, counted once across the restart", held)
	}
	got = changes()
	if len(got) != 2 || got[1].From != "mem-32" || got[1].To != "base" || !got[1].At.Equal(at.Add(time.Hour)) {
		t.Fatalf("changes after the return = %+v; want mem-32 to base once", got)
	}
	var closed bool
	if err := db.db.QueryRowContext(ctx, "SELECT size='' AND since=observed AND observed=? FROM usage_size WHERE run=?",
		at.Add(time.Hour).UnixNano(), run.ID).Scan(&closed); err != nil || !closed {
		t.Fatalf("size clock after return: closed %v, %v", closed, err)
	}
}

// A sandbox changed back to the launch size has nothing to return when it
// is removed: its operations end, and the ledger gets no change, only the
// end of the time held, with usage recorded or not.
func TestSizeUsageRemovalAtLaunchSize(t *testing.T) {
	for _, usage := range []bool{false, true} {
		db := openTestDB(t)
		ctx := t.Context()
		workspace, member := mustCreateWorkspace(t, db), mustCreateMember(t, db)
		run := mustCreateRun(t, db, workspace.ID, member.ID, domain.RunRunning)
		at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
		if usage {
			if err := db.RecordSizeHeld(ctx, run.ID, "base", at); err != nil {
				t.Fatal(err)
			}
		}
		up := sizeOpFor(run, at)
		back := &SizeOp{RunID: run.ID, WorkspaceID: run.WorkspaceID, FromSize: "mem-32", FromMemory: 32 << 30,
			ToSize: "base", ToMemory: 16 << 30, ByAgent: true, Reason: "the build is over", CreatedAt: at.Add(time.Hour)}
		for _, op := range []*SizeOp{up, back} {
			if err := db.CreateSizeOp(ctx, op); err != nil {
				t.Fatal(err)
			}
			approveSizeOp(t, db, op, member.ID)
			for i, step := range [][2]SizeOpState{{SizeOpPending, SizeOpStopping}, {SizeOpStopping, SizeOpStarting}} {
				if _, err := db.AdvanceSizeOp(ctx, op.ID, step[0], step[1], "", op.CreatedAt.Add(time.Duration(i+1)*time.Second)); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := db.CompleteSizeOp(ctx, op.ID, usage, op.CreatedAt.Add(time.Minute)); err != nil {
				t.Fatalf("usage %v: complete %s to %s: %v", usage, op.FromSize, op.ToSize, err)
			}
		}
		returned, err := db.ReturnRunSize(ctx, run.ID, back.ID, true, usage, at.Add(3*time.Hour))
		if err != nil || returned != nil {
			t.Fatalf("usage %v: the removal returned %+v, %v; want nothing to return", usage, returned, err)
		}
		held, err := db.HeldSizeOps(ctx)
		if err != nil || len(held) != 0 {
			t.Fatalf("usage %v: held after the removal = %+v, %v", usage, held, err)
		}
		lines, err := db.OwedSizeLines(ctx)
		if _, owedErr := db.OwedSizeReturn(ctx, run.ID); err != nil || len(lines) != 0 || !errors.Is(owedErr, ErrNotFound) {
			t.Fatalf("usage %v: owed lines %+v, %v, owed return %v; want none", usage, lines, err, owedErr)
		}
		var changes int
		for _, r := range readSizeUsage(t, db) {
			if r.Change != nil {
				changes++
			}
		}
		var rows, active int
		if err = db.db.QueryRowContext(ctx, "SELECT COUNT(*), COUNT(NULLIF(size,'')) FROM usage_size").Scan(&rows, &active); err != nil {
			t.Fatal(err)
		}
		if changes != 2*boolToInt(usage) || rows != boolToInt(usage) || active != 0 {
			t.Fatalf("usage %v: %d changes, %d rows, %d active clocks", usage, changes, rows, active)
		}
	}
}

// A VM never stops for a size change under a helper: an operation does not
// go past pending while its session shares its VM, and a helper takes no
// place in a VM whose operation is past pending.
func TestSizeOpHelperExclusion(t *testing.T) {
	t.Parallel()
	db := openTestDB(t)
	ctx := t.Context()
	runs := helperSlotRuns(t, db, 3)
	host, helper, later := runs[0], runs[1], runs[2]
	at := time.Unix(100, 0).UTC()
	hostRun, err := db.GetRun(ctx, host)
	if err != nil {
		t.Fatal(err)
	}
	op := sizeOpFor(hostRun, at)
	if err = db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	approveSizeOp(t, db, op, hostRun.MemberID)
	if _, err := db.PlaceHelper(ctx, helper, host, 0, "a", 4, at); err != nil {
		t.Fatalf("a helper beside a session whose size change only waits: %v", err)
	}
	if _, err := db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at); !errors.Is(err, ErrSharedVM) {
		t.Fatalf("the stop of a VM that holds a helper: %v, want ErrSharedVM", err)
	}
	if got, err := db.OpenSizeOp(ctx, host); err != nil || got.State != SizeOpPending {
		t.Fatalf("the refused operation = %+v, %v; want it still pending", got, err)
	}
	if err := db.MoveHelperSlot(ctx, helper, "a", HelperRemoved, at, HelperStarting); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][2]SizeOpState{{SizeOpPending, SizeOpStopping}, {SizeOpStopping, SizeOpStarting}, {SizeOpStarting, SizeOpReverting}} {
		if _, err := db.AdvanceSizeOp(ctx, op.ID, step[0], step[1], "", at); err != nil {
			t.Fatalf("%s to %s once the helper is removed: %v", step[0], step[1], err)
		}
		if _, err := db.PlaceHelper(ctx, host, later, 0, "a", 4, at); !errors.Is(err, ErrConflict) {
			t.Fatalf("placing a helper whose size change is %s: %v, want ErrConflict", step[1], err)
		}
		if _, err := db.PlaceHelper(ctx, later, host, 0, "a", 4, at); !errors.Is(err, ErrConflict) {
			t.Fatalf("a helper in a VM whose size change is %s: %v, want ErrConflict", step[1], err)
		}
	}
	if _, err := db.AdvanceSizeOp(ctx, op.ID, SizeOpReverting, SizeOpUndone, "", at); err != nil {
		t.Fatal(err)
	}
	if _, err := db.PlaceHelper(ctx, later, host, 0, "a", 4, at); err != nil {
		t.Fatalf("a helper once the size change ended: %v", err)
	}
}

func TestSizeConsentRequiresCurrentOwner(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	owner, next := mustCreateMember(t, db), mustCreateTeammate(t, db)
	run := mustCreateRun(t, db, mustCreateWorkspace(t, db).ID, owner.ID, domain.RunRunning)
	at := time.Unix(100, 0).UTC()
	op := sizeOpFor(run, at)
	op.ByAgent, op.AskedBy = false, owner.ID
	if err := db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSizeConsent(ctx, op.ID, 0, owner.ID, true, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("answer without a card = %v", err)
	}
	for _, step := range []SizeOpState{SizeOpStopping, SizeOpStarting, SizeOpReverting} {
		if _, err := db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, step, "", at); !errors.Is(err, ErrConflict) {
			t.Fatalf("owner request without consent reached %s, error %v", step, err)
		}
	}
	approveSizeOp(t, db, op, owner.ID)
	if err := db.TransferRun(ctx, run.ID, next.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at); !errors.Is(err, ErrConflict) {
		t.Fatalf("stop with previous owner's consent = %v", err)
	}
}

func TestSizeConsentBoundToVMGenerationAcrossReopen(t *testing.T) {
	path := templateDBPath(t)
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	run := &domain.Run{WorkspaceID: mustCreateWorkspace(t, db).ID, MemberID: mustCreateMember(t, db).ID,
		Mode: domain.LaunchTUI, Status: domain.RunRunning, Machine: "test", VMGeneration: 1}
	if err = db.CreateRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	at := time.Unix(100, 0).UTC()
	op := sizeOpFor(run, at)
	if err = db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	approveSizeOp(t, db, op, run.MemberID)
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	got, err := db.OpenSizeOp(ctx, run.ID)
	if err != nil || got.ID != op.ID || got.VMGeneration != 1 || got.AskRev != 1 || got.State != SizeOpPending {
		t.Fatalf("reopened operation = %+v, %v", got, err)
	}
	if err = db.SetSizeConsent(ctx, op.ID, got.AskRev, run.MemberID, true, at); !errors.Is(err, ErrConflict) {
		t.Fatalf("repeated answer = %v", err)
	}
	if _, err = db.BumpVMGeneration(ctx, run.ID, got.VMGeneration); err != nil {
		t.Fatal(err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at); !errors.Is(err, ErrConflict) {
		t.Fatalf("stop after generation changed = %v", err)
	}
	if _, err = db.AskSizeOp(ctx, op.ID, "another card", at); !errors.Is(err, ErrConflict) {
		t.Fatalf("ask after generation changed = %v", err)
	}
	if _, err = db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpDropped, "VM changed", at); err != nil {
		t.Fatal(err)
	}
}

func TestSizeOpHelperRace(t *testing.T) {
	db := openTestDB(t)
	ctx := t.Context()
	runs := helperSlotRuns(t, db, 2)
	host, err := db.GetRun(ctx, runs[0])
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(100, 0).UTC()
	op := sizeOpFor(host, at)
	if err = db.CreateSizeOp(ctx, op); err != nil {
		t.Fatal(err)
	}
	approveSizeOp(t, db, op, host.MemberID)

	placed := make(chan error, 1)
	go func() {
		_, err := db.PlaceHelper(ctx, runs[1], host.ID, 0, "a", 1, at)
		placed <- err
	}()
	_, stopErr := db.AdvanceSizeOp(ctx, op.ID, SizeOpPending, SizeOpStopping, "", at)
	placeErr := <-placed
	placedFirst := placeErr == nil && errors.Is(stopErr, ErrSharedVM)
	stoppedFirst := stopErr == nil && errors.Is(placeErr, ErrConflict)
	if !placedFirst && !stoppedFirst {
		t.Fatalf("expected exactly one winner, placement %v, stop %v", placeErr, stopErr)
	}
}
