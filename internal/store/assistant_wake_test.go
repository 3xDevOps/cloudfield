package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

var wakeT0 = time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)

type wakeFixture struct {
	t      *testing.T
	ctx    context.Context
	db     *DB
	ws     *domain.Workspace
	member *domain.Member
	run    *domain.Run
	n      int
}

func newWakeStoreFixture(t *testing.T) *wakeFixture {
	t.Helper()
	db := openTestDB(t)
	f := &wakeFixture{t: t, ctx: context.Background(), db: db, ws: mustCreateWorkspace(t, db), member: mustCreateMember(t, db)}
	if err := db.GrantWorkspace(f.ctx, f.ws.ID, f.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	f.run = mustCreateRun(t, db, f.ws.ID, f.member.ID, domain.RunRunning)
	return f
}

// event records an open event of f's member on run, in tree and at level,
// at wakeT0 plus n seconds, and returns it.
func (f *wakeFixture) event(run *domain.Run, tree domain.RunID, level string) *MemberEvent {
	f.t.Helper()
	f.n++
	e := &MemberEvent{MemberID: run.MemberID, NeedKey: fmt.Sprintf("input:%s:%d", run.ID, f.n), Kind: "input", State: MemberEventOpen,
		RunID: run.ID, TreeRoot: tree, Level: level, Priority: BlockingPriority, CreatedAt: wakeT0.Add(time.Duration(f.n) * time.Second),
		Payload: MemberEventPayload{WorkspaceID: run.WorkspaceID}}
	if _, err := f.db.RecordMemberEvent(f.ctx, e); err != nil {
		f.t.Fatal(err)
	}
	return e
}

// closed closes every batch due by an hour after wakeT0.
func (f *wakeFixture) closed() {
	f.t.Helper()
	if _, err := f.db.CloseWakeBatches(f.ctx, wakeT0.Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *wakeFixture) state(e *MemberEvent) (string, string, int) {
	f.t.Helper()
	var state, batch string
	var attempts int
	if err := f.db.db.QueryRowContext(f.ctx, `SELECT state, COALESCE(batch_id, ''), attempts FROM member_events WHERE id = ?`, e.ID).
		Scan(&state, &batch, &attempts); err != nil {
		f.t.Fatal(err)
	}
	return state, batch, attempts
}

func (f *wakeFixture) wake(batch string) *Wake {
	f.t.Helper()
	w, err := f.db.GetWake(f.ctx, batch)
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

// started claims and starts the wake of e's batch.
func (f *wakeFixture) started(e *MemberEvent) string {
	f.t.Helper()
	if _, err := f.db.ClaimWake(f.ctx, e.BatchID, wakeT0.Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
	if s, err := f.db.StartWake(f.ctx, e.BatchID, wakeT0.Add(time.Hour), 100); err != nil || !s.Started {
		f.t.Fatalf("StartWake = %+v, %v", s, err)
	}
	return e.BatchID
}

func TestOneWakePerBatch(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	if _, err := f.db.ClaimWake(f.ctx, e.BatchID, wakeT0); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim of an open batch = %v; want ErrConflict", err)
	}
	f.closed()
	due, err := f.db.DueWakeBatches(f.ctx, wakeT0.Add(time.Hour), 10)
	if err != nil || len(due) != 1 || due[0].ID != e.BatchID {
		t.Fatalf("due = %+v, %v; want the closed batch", due, err)
	}
	w, err := f.db.ClaimWake(f.ctx, e.BatchID, wakeT0.Add(time.Hour))
	if err != nil || w.State != WakeClaimed || w.Member != f.member.ID {
		t.Fatalf("claim = %+v, %v; want claimed", w, err)
	}
	if _, err = f.db.ClaimWake(f.ctx, e.BatchID, wakeT0.Add(time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("second claim = %v; want ErrConflict", err)
	}
	if state, _, _ := f.state(e); state != MemberEventWoken {
		t.Fatalf("event after the claim = %s; want woken", state)
	}
	if due, err = f.db.DueWakeBatches(f.ctx, wakeT0.Add(time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatalf("due after the claim = %+v, %v; want none", due, err)
	}
	if claimed, err := f.db.ClaimedWakes(f.ctx); err != nil || len(claimed) != 1 || claimed[0].BatchID != e.BatchID {
		t.Fatalf("claimed wakes = %+v, %v", claimed, err)
	}
}

func TestOneLiveWakePerMember(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	other := mustCreateRun(t, f.db, f.ws.ID, f.member.ID, domain.RunRunning)
	a, b := f.event(f.run, f.run.ID, "own"), f.event(other, other.ID, "own")
	f.closed()
	f.started(a)
	if _, err := f.db.ClaimWake(f.ctx, b.BatchID, wakeT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.StartWake(f.ctx, b.BatchID, wakeT0.Add(time.Hour), 100); !errors.Is(err, ErrConflict) {
		t.Fatalf("second live wake = %v; want ErrConflict", err)
	}
	if w := f.wake(b.BatchID); w.State != WakeClaimed {
		t.Fatalf("second wake = %s; want still claimed", w.State)
	}
	if use, err := f.db.BudgetUse(f.ctx, f.member.ID, wakeT0.Add(time.Hour)); err != nil || use.Wakes != 1 {
		t.Fatalf("use = %+v, %v; want only the started wake charged", use, err)
	}
	if live, err := f.db.LiveWakes(f.ctx); err != nil || len(live) != 1 || live[0].BatchID != a.BatchID {
		t.Fatalf("live wakes = %+v, %v", live, err)
	}
}

func TestBatchesSplitBySessionTreeAndLevel(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	other := mustCreateRun(t, f.db, f.ws.ID, f.member.ID, domain.RunRunning)
	a1, a2 := f.event(f.run, f.run.ID, "own"), f.event(f.run, f.run.ID, "own")
	low := f.event(f.run, f.run.ID, "outside")
	b := f.event(other, other.ID, "own")
	if a1.BatchID != a2.BatchID {
		t.Fatalf("one tree and level made batches %s and %s; want one", a1.BatchID, a2.BatchID)
	}
	if low.BatchID == a1.BatchID || b.BatchID == a1.BatchID || b.BatchID == low.BatchID {
		t.Fatalf("batches %s, %s, %s; want one per tree and level", a1.BatchID, low.BatchID, b.BatchID)
	}
	batches, err := f.db.WakeBatches(f.ctx, f.member.ID)
	if err != nil || len(batches) != 3 {
		t.Fatalf("batches = %+v, %v; want three", batches, err)
	}
	for _, bt := range batches {
		if bt.ID == low.BatchID && (bt.TreeRoot != f.run.ID || bt.Level != "outside") {
			t.Fatalf("batch = %+v; want its tree and level", bt)
		}
	}
}

func TestReturnedEventJoinsANewBatchAfterBackoff(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	at := wakeT0.Add(time.Hour)
	next := at.Add(5 * time.Minute)
	if ended, err := f.db.EndWake(f.ctx, batch, at, WakeEnd{State: WakeFailed, Ended: "failed", Error: "container did not start",
		Unhandled: MemberEventOpen, NotBefore: &next, Refund: true}); err != nil || !ended {
		t.Fatalf("EndWake = %v, %v", ended, err)
	}
	state, newBatch, attempts := f.state(e)
	if state != MemberEventOpen || attempts != 1 || newBatch == "" || newBatch == batch {
		t.Fatalf("returned event = %s in %q after %d attempts; want open in a new batch after 1", state, newBatch, attempts)
	}
	if use, err := f.db.BudgetUse(f.ctx, f.member.ID, at); err != nil || use.Wakes != 0 {
		t.Fatalf("use = %+v, %v; want the start that sent nothing refunded", use, err)
	}
	if _, err := f.db.CloseWakeBatches(f.ctx, at.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if due, err := f.db.DueWakeBatches(f.ctx, next.Add(-time.Second), 10); err != nil || len(due) != 0 {
		t.Fatalf("due before its backoff = %+v, %v; want none", due, err)
	}
	if due, err := f.db.DueWakeBatches(f.ctx, next, 10); err != nil || len(due) != 1 || due[0].ID != newBatch {
		t.Fatalf("due after its backoff = %+v, %v; want the new batch", due, err)
	}
	// Past MaxWakeAttempts an event goes to the inbox instead.
	for i := 2; i <= MaxWakeAttempts+1; i++ {
		_, b, _ := f.state(e)
		if _, err := f.db.CloseWakeBatches(f.ctx, next.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.ClaimWake(f.ctx, b, next); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.StartWake(f.ctx, b, next, 100); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.EndWake(f.ctx, b, next, WakeEnd{State: WakeFailed, Unhandled: MemberEventOpen, NotBefore: &next, Refund: true}); err != nil {
			t.Fatal(err)
		}
	}
	if state, _, attempts := f.state(e); state != MemberEventInbox || attempts != MaxWakeAttempts {
		t.Fatalf("event after %d attempts = %s; want the inbox", attempts, state)
	}
}

func TestWakeTransitionsAreConditional(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	at := wakeT0.Add(time.Hour)
	if err := f.db.RecordWakeExec(f.ctx, batch, 1, "exec-1"); err != nil {
		t.Fatal(err)
	}
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, at, 512, WakePush{}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, at, 512, WakePush{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("second MarkWakeSent = %v; want ErrConflict", err)
	}
	if err := f.db.RequeueWake(f.ctx, batch, 1, wakeT0); !errors.Is(err, ErrConflict) {
		t.Fatalf("requeue of a sent wake = %v; want ErrConflict", err)
	}
	end := WakeEnd{State: WakeDone, Ended: "done", Reply: "picked", Handled: []string{e.NeedKey}, Unhandled: MemberEventInbox, Refund: true}
	if ended, err := f.db.EndWake(f.ctx, batch, at, end); err != nil || !ended {
		t.Fatalf("EndWake = %v, %v", ended, err)
	}
	if ended, err := f.db.EndWake(f.ctx, batch, at, WakeEnd{State: WakeCancelled, Unhandled: MemberEventInbox}); err != nil || ended {
		t.Fatalf("second EndWake = %v, %v; want nothing moved", ended, err)
	}
	w := f.wake(batch)
	if w.State != WakeDone || w.ExecIdentity != "exec-1" || w.SentAt == nil || w.PromptBytes != 512 || w.Reply != "picked" {
		t.Fatalf("wake = %+v", w)
	}
	if use, err := f.db.BudgetUse(f.ctx, f.member.ID, at); err != nil || use.Wakes != 1 {
		t.Fatalf("use = %+v, %v; want the sent wake's charge kept despite Refund", use, err)
	}
	if state, _, _ := f.state(e); state != MemberEventWoken {
		t.Fatalf("handled event = %s; want woken", state)
	}
	if err := f.db.RecordWakeExec(f.ctx, batch, 1, "exec-2"); !errors.Is(err, ErrConflict) {
		t.Fatalf("exec on an ended wake = %v; want ErrConflict", err)
	}
	if _, err := f.db.NoteWakeCall(f.ctx, batch, WakeTry{Method: "run.inject", Outcome: WakeCallParked}, ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("a call on an ended wake = %v; want ErrConflict", err)
	}
}

func TestWakeNotesCallsAndStreaks(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	if err := f.db.MarkWakeSent(f.ctx, batch, 1, wakeT0.Add(time.Hour), 1, WakePush{}); err != nil {
		t.Fatal(err)
	}
	for i, c := range []struct {
		outcome, card string
		row, total    int
	}{
		{WakeCallParked, "card-1", 1, 1},
		{WakeCallRead, "", 0, 1},
		{WakeCallRefused, "", 1, 2},
		{WakeCallRecorded, "", 0, 2},
		{WakeCallParked, "card-2", 1, 3},
	} {
		got, err := f.db.NoteWakeCall(f.ctx, batch, WakeTry{Method: "run.inject", Outcome: c.outcome, Reason: "r"}, c.card)
		if err != nil || got.InRow != c.row || got.Total != c.total || got.Stopped != "" {
			t.Fatalf("call %d = %+v, %v; want %d in a row, %d in all", i, got, err, c.row, c.total)
		}
	}
	w := f.wake(batch)
	if len(w.Tried) != 3 || len(w.Cards) != 2 || w.Cards[1] != "card-2" || w.ToolCalls != 5 {
		t.Fatalf("wake = %+v; want three tried, two cards, five calls", w)
	}
}

func TestWakePackHoldsOnlyTheMembersWokenEvents(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	bob := mustCreateTeammate(t, f.db)
	grant := func(ws domain.WorkspaceID) {
		if _, err := f.db.SetGrant(f.ctx, GrantChange{Member: f.member.ID, Workspace: ws, Capabilities: []GrantCapability{CapActMessage},
			Writer: GrantWriter{By: f.member.ID, Via: "cli"}}); err != nil {
			t.Fatal(err)
		}
	}
	grant(f.ws.ID)
	foreignWS, adoptWS := f.workspace("foreign"), f.workspace("adopt")
	grant(foreignWS.ID)
	grant(adoptWS.ID)
	child := mustCreateRun(t, f.db, f.ws.ID, f.member.ID, domain.RunRunning)
	foreign := mustCreateRun(t, f.db, foreignWS.ID, f.member.ID, domain.RunRunning)
	adopt := mustCreateRun(t, f.db, adoptWS.ID, f.member.ID, domain.RunRunning)
	handed := f.event(child, f.run.ID, "own")
	stale := f.event(foreign, f.run.ID, "own")
	unadopted := f.event(adopt, f.run.ID, "own")
	settled := f.event(f.run, f.run.ID, "own")
	kept := f.event(f.run, f.run.ID, "own")
	f.closed()
	if _, err := f.db.ClaimWake(f.ctx, kept.BatchID, wakeT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := f.db.TransferRun(f.ctx, child.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	// Rows left woken while their session changed hands or awaits
	// adoption, as no handoff of this store would leave them.
	if _, err := f.db.db.ExecContext(f.ctx, `UPDATE runs SET member_id = ? WHERE id = ?`, bob.ID, foreign.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.db.ExecContext(f.ctx, `UPDATE runs SET adoption_needed = 1 WHERE id = ?`, adopt.ID); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*MemberEvent{stale, unadopted} {
		if state, _, _ := f.state(e); state != MemberEventWoken {
			t.Fatalf("event %s = %s; want left woken", e.NeedKey, state)
		}
	}
	if moved, err := f.db.MoveMemberEvent(f.ctx, f.member.ID, settled.NeedKey, MemberEventWoken, MemberEventHandled, wakeT0.Add(time.Hour)); err != nil || !moved {
		t.Fatalf("settle = %v, %v", moved, err)
	}
	s, err := f.db.WakeState(f.ctx, f.member.ID, kept.BatchID)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Events) != 1 || s.Events[0].ID != kept.ID || s.Events[0].ID == handed.ID || !slices.Equal(s.Batch.NeedKeys, []string{kept.NeedKey}) {
		t.Fatalf("pack events = %+v, keys %v; want only the woken event of a session the member owns", s.Events, s.Batch.NeedKeys)
	}
	if len(s.Runs) != 1 || s.Runs[f.run.ID] == nil {
		t.Fatalf("pack sessions = %v; want only %s", s.Runs, f.run.ID)
	}
	if len(s.Authority) != 1 || s.Authority[f.ws.ID] == nil {
		t.Fatalf("pack authority = %v; want only %s", s.Authority, f.ws.ID)
	}
	if len(s.Questions) != 0 {
		t.Fatalf("pack questions = %v; want none", s.Questions)
	}
}

func TestWakeHoldsAreKeptPerMember(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	until := wakeT0.Add(time.Hour)
	if err := f.db.HoldWakes(f.ctx, WakeHold{Member: f.member.ID, Reason: WakeHoldUsageLimit, Agent: "claude", Error: "rate limited", Since: wakeT0, Until: &until}); err != nil {
		t.Fatal(err)
	}
	h, err := f.db.WakeHold(f.ctx, f.member.ID)
	if err != nil || h == nil || h.Reason != WakeHoldUsageLimit || h.Until == nil || !h.Until.Equal(until) || h.Error != "rate limited" {
		t.Fatalf("hold = %+v, %v", h, err)
	}
	if err = f.db.ReleaseWakeHold(f.ctx, h); err != nil {
		t.Fatal(err)
	}
	if h, err = f.db.WakeHold(f.ctx, f.member.ID); err != nil || h != nil {
		t.Fatalf("hold after release = %+v, %v; want none", h, err)
	}
}

func TestPruneWakesKeepsTheirEvents(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	at := wakeT0.Add(time.Hour)
	if _, err := f.db.EndWake(f.ctx, batch, at, WakeEnd{State: WakeFailed, Unhandled: MemberEventInbox, Refund: true}); err != nil {
		t.Fatal(err)
	}
	if n, err := f.db.PruneWakes(f.ctx, at); err != nil || n != 0 {
		t.Fatalf("prune before it ended = %d, %v; want none", n, err)
	}
	if n, err := f.db.PruneWakes(f.ctx, at.Add(time.Second)); err != nil || n != 1 {
		t.Fatalf("prune = %d, %v; want its batch", n, err)
	}
	if _, err := f.db.GetWake(f.ctx, batch); !errors.Is(err, ErrNotFound) {
		t.Fatalf("pruned wake = %v; want ErrNotFound", err)
	}
	if state, b, _ := f.state(e); state != MemberEventInbox || b != "" {
		t.Fatalf("event of a pruned wake = %s in %q; want kept in the inbox, out of any batch", state, b)
	}
}
