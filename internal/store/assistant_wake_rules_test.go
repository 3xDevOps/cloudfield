package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
)

func (f *wakeFixture) claim(e *MemberEvent) {
	f.t.Helper()
	if _, err := f.db.ClaimWake(f.ctx, e.BatchID, wakeT0.Add(time.Hour)); err != nil {
		f.t.Fatal(err)
	}
}

func (f *wakeFixture) charges() int {
	f.t.Helper()
	use, err := f.db.BudgetUse(f.ctx, f.member.ID, wakeT0.Add(time.Hour))
	if err != nil {
		f.t.Fatal(err)
	}
	return use.Wakes
}

func (f *wakeFixture) workspace(name string) *domain.Workspace {
	f.t.Helper()
	ws := &domain.Workspace{Name: name}
	if err := f.db.CreateWorkspace(f.ctx, ws); err != nil {
		f.t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(f.ctx, ws.ID, f.member.ID, ""); err != nil {
		f.t.Fatal(err)
	}
	return ws
}

func TestPackLeavesOutWorkspacesTheMemberNoLongerReaches(t *testing.T) {
	t.Parallel()
	for _, revoke := range []string{"primary", "extra"} {
		t.Run(revoke, func(t *testing.T) {
			t.Parallel()
			f := newWakeStoreFixture(t)
			extra := f.workspace("lib")
			if _, err := f.db.db.ExecContext(f.ctx, `INSERT INTO run_repos (run_id, position, workspace_id, name, mount_path, base_branch, base_commit)
				VALUES (?, 1, ?, 'lib', '/work/lib', 'main', 'abc')`, f.run.ID, extra.ID); err != nil {
				t.Fatal(err)
			}
			e := f.event(f.run, f.run.ID, "own")
			f.closed()
			f.claim(e)
			ws := f.ws.ID
			if revoke == "extra" {
				ws = extra.ID
			}
			if err := f.db.RevokeWorkspaceGrant(f.ctx, ws, f.member.ID, ""); err != nil {
				t.Fatal(err)
			}
			s, err := f.db.WakeState(f.ctx, f.member.ID, e.BatchID)
			if err != nil || len(s.Events) != 0 || len(s.Runs) != 0 || len(s.Questions) != 0 || len(s.Authority) != 0 || len(s.Batch.NeedKeys) != 0 {
				t.Fatalf("pack = %+v, %v; want nothing of a workspace the member no longer reaches", s, err)
			}
			start, err := f.db.StartWake(f.ctx, e.BatchID, wakeT0.Add(time.Hour), 100)
			if err != nil || start.State != WakeSkipped || f.charges() != 0 {
				t.Fatalf("start = %+v, %v, charges %d; want skipped, uncharged", start, err, f.charges())
			}
			if state, batch, _ := f.state(e); state != MemberEventDropped || batch != "" {
				t.Fatalf("event = %s in %q; want dropped, out of the batch", state, batch)
			}
		})
	}
}

func (f *wakeFixture) question(text string) (*Question, *MemberEvent) {
	f.t.Helper()
	f.n++
	q := &Question{RunID: f.run.ID, Source: QuestionFromAsk, IdempotencyKey: text, Text: text, Urgency: "blocking", CreatedAt: wakeT0}
	if _, err := f.db.CreateQuestion(f.ctx, q, 0); err != nil {
		f.t.Fatal(err)
	}
	e := &MemberEvent{MemberID: f.member.ID, NeedKey: domain.QuestionNeed(q.ID), Kind: "question", State: MemberEventOpen, RunID: f.run.ID,
		TreeRoot: f.run.ID, Level: "own", Priority: BlockingPriority, CreatedAt: wakeT0.Add(time.Duration(f.n) * time.Second),
		Payload: MemberEventPayload{WorkspaceID: f.ws.ID}}
	if _, err := f.db.RecordMemberEvent(f.ctx, e); err != nil {
		f.t.Fatal(err)
	}
	return q, e
}

func TestSettledQuestionIsNotChargedOrPacked(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	if _, err := f.db.db.ExecContext(f.ctx, `UPDATE workspaces SET questions = 1 WHERE id = ?`, f.ws.ID); err != nil {
		t.Fatal(err)
	}
	answered, ae := f.question("keep the token?")
	archived, re := f.question("rotate the key?")
	f.closed()
	f.claim(ae)
	if _, _, err := f.db.CloseQuestion(f.ctx, QuestionClose{ID: answered.ID, To: "answered", Answer: "keep", AnsweredBy: f.member.ID,
		AnsweredThrough: "cli", At: wakeT0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	start, err := f.db.StartWake(f.ctx, ae.BatchID, wakeT0.Add(time.Hour), 100)
	if err != nil || !start.Started {
		t.Fatalf("start = %+v, %v; want started for the open question", start, err)
	}
	if state, batch, _ := f.state(ae); state != MemberEventHandled || batch != "" {
		t.Fatalf("answered question's event = %s in %q; want handled, out of the batch", state, batch)
	}
	if _, err = f.db.db.ExecContext(f.ctx, `UPDATE questions SET state = 'dismissed' WHERE id = ?`, archived.ID); err != nil {
		t.Fatal(err)
	}
	s, err := f.db.WakeState(f.ctx, f.member.ID, ae.BatchID)
	if err != nil || len(s.Events) != 0 || len(s.Questions) != 0 || len(s.Batch.NeedKeys) != 0 {
		t.Fatalf("pack = %+v, %v; want neither closed question", s, err)
	}
	if re.BatchID != ae.BatchID {
		t.Fatalf("questions in batches %s and %s; want one", re.BatchID, ae.BatchID)
	}

	g := newWakeStoreFixture(t)
	if _, err = g.db.db.ExecContext(g.ctx, `UPDATE workspaces SET questions = 1 WHERE id = ?`, g.ws.ID); err != nil {
		t.Fatal(err)
	}
	q, e := g.question("keep the token?")
	g.closed()
	g.claim(e)
	if _, _, err = g.db.CloseQuestion(g.ctx, QuestionClose{ID: q.ID, To: "answered", Answer: "keep", AnsweredBy: g.member.ID,
		AnsweredThrough: "cli", At: wakeT0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if start, err = g.db.StartWake(g.ctx, e.BatchID, wakeT0.Add(time.Hour), 100); err != nil || start.State != WakeSkipped || g.charges() != 0 {
		t.Fatalf("start = %+v, %v, charges %d; want skipped, uncharged", start, err, g.charges())
	}
}

func TestSettlingAnEventEndsItWhicheverWinsARetry(t *testing.T) {
	t.Parallel()
	for _, retryFirst := range []bool{true, false} {
		f := newWakeStoreFixture(t)
		e := f.event(f.run, f.run.ID, "own")
		f.closed()
		batch := f.started(e)
		at := wakeT0.Add(time.Hour)
		retry := func() {
			next := at.Add(5 * time.Minute)
			if _, err := f.db.EndWake(f.ctx, batch, at, WakeEnd{State: WakeFailed, Unhandled: MemberEventOpen, NotBefore: &next, Refund: true}); err != nil {
				t.Fatal(err)
			}
		}
		settle := func() {
			if moved, err := f.db.SettleMemberEvent(f.ctx, f.member.ID, e.NeedKey, at); err != nil || !moved {
				t.Fatalf("settle = %v, %v", moved, err)
			}
		}
		if retryFirst {
			retry()
			settle()
		} else {
			settle()
			retry()
		}
		if state, b, _ := f.state(e); state != MemberEventHandled || b != "" {
			t.Fatalf("retry first %v: event = %s in %q; want handled, out of any batch", retryFirst, state, b)
		}
		batches, err := f.db.WakeBatches(f.ctx, f.member.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range batches {
			if slices.Contains(b.NeedKeys, e.NeedKey) {
				t.Fatalf("retry first %v: batch %s still lists the settled need", retryFirst, b.ID)
			}
		}
	}
}

func TestOpenEventOfASessionTheMemberDoesNotOwnIsNotRecorded(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	bob := mustCreateTeammate(t, f.db)
	if err := f.db.TransferRun(f.ctx, f.run.ID, bob.ID); err != nil {
		t.Fatal(err)
	}
	e := &MemberEvent{MemberID: f.member.ID, NeedKey: "input:x", Kind: "input", State: MemberEventOpen, RunID: f.run.ID,
		TreeRoot: f.run.ID, Level: "own", CreatedAt: wakeT0}
	created, err := f.db.RecordMemberEvent(f.ctx, e)
	if err != nil || created || e.ID != "" {
		t.Fatalf("record = %v, %v, %+v; want nothing recorded", created, err, e)
	}
	if batches, err := f.db.WakeBatches(f.ctx, f.member.ID); err != nil || len(batches) != 0 {
		t.Fatalf("batches = %+v, %v; want none", batches, err)
	}
}

func TestAStartWhileAnotherIsLiveChargesNothing(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	other := mustCreateRun(t, f.db, f.ws.ID, f.member.ID, domain.RunRunning)
	a, b := f.event(f.run, f.run.ID, "own"), f.event(other, other.ID, "own")
	f.closed()
	f.claim(a)
	f.claim(b)
	at := wakeT0.Add(time.Hour)
	sa, err := f.db.StartWake(f.ctx, a.BatchID, at, 1)
	if err != nil || !sa.Started {
		t.Fatalf("start a = %+v, %v", sa, err)
	}
	if _, err = f.db.StartWake(f.ctx, b.BatchID, at, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("start b while a is live = %v; want ErrConflict", err)
	}
	if w := f.wake(b.BatchID); w.State != WakeClaimed {
		t.Fatalf("b = %s; want still claimed", w.State)
	}
	if state, _, _ := f.state(b); state != MemberEventWoken {
		t.Fatalf("b's event = %s; want woken", state)
	}
	if err = f.db.RequeueWake(f.ctx, a.BatchID, sa.Attempt); err != nil {
		t.Fatal(err)
	}
	if sb, err := f.db.StartWake(f.ctx, b.BatchID, at, 1); err != nil || !sb.Started {
		t.Fatalf("start b after a was requeued = %+v, %v; want started", sb, err)
	}
}

func TestALateRequeueCannotUndoANewerStart(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	f.claim(e)
	at := wakeT0.Add(time.Hour)
	first, err := f.db.StartWake(f.ctx, e.BatchID, at, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.RequeueWake(f.ctx, e.BatchID, first.Attempt); err != nil {
		t.Fatal(err)
	}
	second, err := f.db.StartWake(f.ctx, e.BatchID, at, 100)
	if err != nil || second.Attempt == first.Attempt {
		t.Fatalf("second start = %+v, %v; want a new attempt", second, err)
	}
	if err = f.db.RecordWakeExec(f.ctx, e.BatchID, second.Attempt, "exec-2"); err != nil {
		t.Fatal(err)
	}
	if err = f.db.RequeueWake(f.ctx, e.BatchID, first.Attempt); !errors.Is(err, ErrConflict) {
		t.Fatalf("late requeue = %v; want ErrConflict", err)
	}
	if err = f.db.RecordWakeExec(f.ctx, e.BatchID, first.Attempt, "exec-1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("late exec = %v; want ErrConflict", err)
	}
	if w := f.wake(e.BatchID); w.ExecIdentity != "exec-2" || f.charges() != 1 {
		t.Fatalf("wake exec %q, charges %d; want exec-2 and one charge", w.ExecIdentity, f.charges())
	}
	if err = f.db.MarkWakeSent(f.ctx, e.BatchID, first.Attempt, at, 1); !errors.Is(err, ErrConflict) {
		t.Fatalf("late send = %v; want ErrConflict", err)
	}
	if w := f.wake(e.BatchID); w.State != WakeStarting || w.SentAt != nil {
		t.Fatalf("wake after a late send = %s, sent %v; want starting, unsent", w.State, w.SentAt)
	}
	if err = f.db.MarkWakeSent(f.ctx, e.BatchID, second.Attempt, at, 1); err != nil {
		t.Fatal(err)
	}
}

// A late end of an earlier try ends nothing, before the newer try sends
// and after, and no end leaves a wake live.
func TestALateEndCannotEndANewerTry(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	f.claim(e)
	at := wakeT0.Add(time.Hour)
	first, err := f.db.StartWake(f.ctx, e.BatchID, at, 100)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.RequeueWake(f.ctx, e.BatchID, first.Attempt); err != nil {
		t.Fatal(err)
	}
	second, err := f.db.StartWake(f.ctx, e.BatchID, at, 100)
	if err != nil {
		t.Fatal(err)
	}
	late := WakeEnd{State: WakeFailed, Error: "exec failed", Unhandled: MemberEventOpen, Refund: true, Attempt: first.Attempt, From: WakeStarting}
	for _, sent := range []bool{false, true} {
		if sent {
			if err = f.db.MarkWakeSent(f.ctx, e.BatchID, second.Attempt, at, 1); err != nil {
				t.Fatal(err)
			}
			late.From = WakeRunning
		}
		if ended, err := f.db.EndWake(f.ctx, e.BatchID, at, late); err != nil || ended {
			t.Fatalf("sent %v: late end = %v, %v; want nothing ended", sent, ended, err)
		}
		if w := f.wake(e.BatchID); w.EndedAt != nil || w.Attempt != second.Attempt || f.charges() != 1 {
			t.Fatalf("sent %v: wake = %s, attempt %d, charges %d; want try %d live with one charge", sent, w.State, w.Attempt, f.charges(), second.Attempt)
		}
		if state, _, _ := f.state(e); state != MemberEventWoken {
			t.Fatalf("sent %v: event = %s; want woken", sent, state)
		}
	}
	if _, err = f.db.EndWake(f.ctx, e.BatchID, at, WakeEnd{State: WakeRunning}); err == nil {
		t.Fatal("an end into a live state was accepted")
	}
	if w := f.wake(e.BatchID); w.State != WakeRunning || w.EndedAt != nil {
		t.Fatalf("wake after an end into a live state = %s, ended %v; want running", w.State, w.EndedAt)
	}
	if ended, err := f.db.EndWake(f.ctx, e.BatchID, at, WakeEnd{State: WakeDone, Attempt: second.Attempt, From: WakeRunning}); err != nil || !ended {
		t.Fatalf("end of the live try = %v, %v; want ended", ended, err)
	}
}

func TestReleaseKeepsAReplacedHold(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	until := wakeT0.Add(time.Hour)
	if err := f.db.HoldWakes(f.ctx, WakeHold{Member: f.member.ID, Reason: WakeHoldUsageLimit, Agent: "claude", Error: "rate limited", Since: wakeT0, Until: &until}); err != nil {
		t.Fatal(err)
	}
	read, err := f.db.WakeHold(f.ctx, f.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.HoldWakes(f.ctx, WakeHold{Member: f.member.ID, Reason: WakeHoldSignedOut, Agent: "claude", Error: "no sign-in", Since: until}); err != nil {
		t.Fatal(err)
	}
	if err = f.db.ReleaseWakeHold(f.ctx, read); err != nil {
		t.Fatal(err)
	}
	if h, err := f.db.WakeHold(f.ctx, f.member.ID); err != nil || h == nil || h.Reason != WakeHoldSignedOut {
		t.Fatalf("hold = %+v, %v; want the newer hold kept", h, err)
	}
}

func TestRetriedBatchClosesAtItsRetryTime(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := &MemberEvent{MemberID: f.member.ID, NeedKey: domain.InputNeed(f.run.ID, "soon"), Kind: "input", State: MemberEventOpen, RunID: f.run.ID,
		TreeRoot: f.run.ID, Level: "own", Priority: 1, CreatedAt: wakeT0}
	if _, err := f.db.RecordMemberEvent(f.ctx, e); err != nil {
		t.Fatal(err)
	}
	f.closed()
	batch := f.started(e)
	at := wakeT0.Add(time.Hour)
	next := at.Add(5 * time.Minute)
	if _, err := f.db.EndWake(f.ctx, batch, at, WakeEnd{State: WakeFailed, Unhandled: MemberEventOpen, NotBefore: &next, Refund: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.CloseWakeBatches(f.ctx, next); err != nil {
		t.Fatal(err)
	}
	_, retry, _ := f.state(e)
	due, err := f.db.DueWakeBatches(f.ctx, next, 10)
	if err != nil || len(due) != 1 || due[0].ID != retry {
		t.Fatalf("due at the retry time = %+v, %v; want the retried batch", due, err)
	}
}

func TestUnplacedEventsJoinTheBatchOfTheirTree(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	other := mustCreateRun(t, f.db, f.ws.ID, f.member.ID, domain.RunRunning)
	var events []*MemberEvent
	for i, r := range []domain.RunID{f.run.ID, other.ID, ""} {
		e := &MemberEvent{MemberID: f.member.ID, NeedKey: "input:" + string(r), Kind: "input", State: MemberEventOpen, RunID: r,
			Priority: BlockingPriority, CreatedAt: wakeT0.Add(time.Duration(i) * time.Second)}
		if _, err := f.db.RecordMemberEvent(f.ctx, e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	if events[0].BatchID != events[1].BatchID {
		t.Fatal("unplaced events did not share a batch")
	}
	f.closed()
	if due, err := f.db.DueWakeBatches(f.ctx, wakeT0.Add(time.Hour), 10); err != nil || len(due) != 0 {
		t.Fatalf("due = %+v, %v; want no batch with no tree", due, err)
	}
	if err := f.db.PlaceUnplacedEvents(f.ctx, wakeT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	batches, err := f.db.WakeBatches(f.ctx, f.member.ID)
	if err != nil || len(batches) != 2 {
		t.Fatalf("batches = %+v, %v; want one per tree", batches, err)
	}
	for _, b := range batches {
		if len(b.NeedKeys) != 1 || b.Level != "outside" || b.NeedKeys[0] != "input:"+string(b.TreeRoot) {
			t.Fatalf("batch = %+v; want one tree's event at level outside", b)
		}
	}
	if state, batch, _ := f.state(events[2]); state != MemberEventInbox || batch != "" {
		t.Fatalf("event of no session = %s in %q; want the inbox", state, batch)
	}
}

func TestPruneWakesDeletesSettledEventsOnly(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	record := func(key, state string, at time.Time) *MemberEvent {
		e := &MemberEvent{MemberID: f.member.ID, NeedKey: key, Kind: "input", State: state, RunID: f.run.ID, TreeRoot: f.run.ID, Level: "own", CreatedAt: at}
		if _, err := f.db.RecordMemberEvent(f.ctx, e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	before := wakeT0.Add(30 * 24 * time.Hour)
	oldHandled := record("input:1", MemberEventHandled, wakeT0)
	oldDropped := record("input:2", MemberEventDropped, wakeT0)
	oldInbox := record("input:3", MemberEventInbox, wakeT0)
	recent := record("input:4", MemberEventHandled, before.Add(time.Hour))
	retrying := record("input:5", MemberEventOpen, wakeT0)
	if _, err := f.db.PruneWakes(f.ctx, before); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*MemberEvent{oldHandled, oldDropped} {
		if _, err := f.db.GetMemberEvent(f.ctx, f.member.ID, e.NeedKey); !errors.Is(err, ErrNotFound) {
			t.Fatalf("old settled event %s = %v; want deleted", e.NeedKey, err)
		}
	}
	for _, e := range []*MemberEvent{oldInbox, recent, retrying} {
		if _, err := f.db.GetMemberEvent(f.ctx, f.member.ID, e.NeedKey); err != nil {
			t.Fatalf("event %s = %v; want kept", e.NeedKey, err)
		}
	}
}

// A woken event names only its own session: a question of another
// session, or a session need with no session, is dropped before a start,
// uncharged, and the pack names nothing of it nor a workspace its payload
// claims.
func TestAWakeNamesOnlyItsEventsOwnSession(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	bob := mustCreateTeammate(t, f.db)
	private := &domain.Workspace{Name: "private"}
	if err := f.db.CreateWorkspace(f.ctx, private); err != nil {
		t.Fatal(err)
	}
	if err := f.db.GrantWorkspace(f.ctx, private.ID, bob.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.db.ExecContext(f.ctx, `UPDATE workspaces SET questions = 1`); err != nil {
		t.Fatal(err)
	}
	bobs := mustCreateRun(t, f.db, private.ID, bob.ID, domain.RunRunning)
	q := &Question{RunID: bobs.ID, Source: QuestionFromAsk, IdempotencyKey: "k", Text: "ship the keys?", Urgency: "blocking", CreatedAt: wakeT0}
	if _, err := f.db.CreateQuestion(f.ctx, q, 0); err != nil {
		t.Fatal(err)
	}
	record := func(key string, run domain.RunID, ws domain.WorkspaceID) *MemberEvent {
		f.n++
		e := &MemberEvent{MemberID: f.member.ID, NeedKey: key, Kind: "question", State: MemberEventOpen, RunID: run, TreeRoot: f.run.ID,
			Level: "own", Priority: BlockingPriority, CreatedAt: wakeT0.Add(time.Duration(f.n) * time.Second), Payload: MemberEventPayload{WorkspaceID: ws}}
		if _, err := f.db.RecordMemberEvent(f.ctx, e); err != nil {
			t.Fatal(err)
		}
		return e
	}

	foreign := record(domain.QuestionNeed(q.ID), f.run.ID, private.ID)
	unbound := record(domain.QuestionNeed(q.ID)+"-x", "", private.ID)
	f.closed()
	f.claim(foreign)
	s, err := f.db.WakeState(f.ctx, f.member.ID, foreign.BatchID)
	if err != nil || len(s.Events) != 0 || len(s.Questions) != 0 || len(s.Authority) != 0 {
		t.Fatalf("pack = %+v, %v; want nothing of another's question", s, err)
	}
	start, err := f.db.StartWake(f.ctx, foreign.BatchID, wakeT0.Add(time.Hour), 100)
	if err != nil || start.State != WakeSkipped || f.charges() != 0 {
		t.Fatalf("start = %+v, %v, charges %d; want skipped, uncharged", start, err, f.charges())
	}
	for _, e := range []*MemberEvent{foreign, unbound} {
		if state, batch, _ := f.state(e); state != MemberEventDropped || batch != "" {
			t.Fatalf("event %s = %s in %q; want dropped, out of the batch", e.NeedKey, state, batch)
		}
	}

	g := newWakeStoreFixture(t)
	forged := &domain.Workspace{Name: "forged"}
	if err = g.db.CreateWorkspace(g.ctx, forged); err != nil {
		t.Fatal(err)
	}
	e := &MemberEvent{MemberID: g.member.ID, NeedKey: domain.InputNeed(g.run.ID, "p1"), Kind: "input", State: MemberEventOpen, RunID: g.run.ID,
		TreeRoot: g.run.ID, Level: "own", Priority: BlockingPriority, CreatedAt: wakeT0, Payload: MemberEventPayload{WorkspaceID: forged.ID}}
	if _, err = g.db.RecordMemberEvent(g.ctx, e); err != nil {
		t.Fatal(err)
	}
	g.closed()
	g.started(e)
	if s, err = g.db.WakeState(g.ctx, g.member.ID, e.BatchID); err != nil || len(s.Events) != 1 || s.Authority[forged.ID] != nil || s.Authority[g.ws.ID] == nil {
		t.Fatalf("pack = %+v, %v; want the session's workspace only", s, err)
	}
}
