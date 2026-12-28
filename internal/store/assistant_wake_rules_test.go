package store

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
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
	if _, _, err := f.db.CloseQuestion(f.ctx, QuestionClose{ID: answered.ID, To: "answered", Kind: "words", Answer: "keep", AnsweredBy: f.member.ID,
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
	// The last question closed after the start: the pack read ends the
	// wake skipped and refunds it, so nothing is prepared or sent.
	if s, serr := f.db.WakeState(f.ctx, f.member.ID, ae.BatchID); !errors.Is(serr, ErrWakeNothingLeft) {
		t.Fatalf("pack = %+v, %v; want ErrWakeNothingLeft", s, serr)
	}
	if w := f.wake(ae.BatchID); w.State != WakeSkipped || w.EndedAt == nil || f.charges() != 0 {
		t.Fatalf("wake after the empty pack read = %s, charges %d; want skipped, uncharged", w.State, f.charges())
	}
	if state, batch, _ := f.state(re); state != MemberEventHandled || batch != "" {
		t.Fatalf("closed question's event = %s in %q; want handled, out of the batch", state, batch)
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
	if _, _, err = g.db.CloseQuestion(g.ctx, QuestionClose{ID: q.ID, To: "answered", Kind: "words", Answer: "keep", AnsweredBy: g.member.ID,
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
	if err = f.db.RequeueWake(f.ctx, a.BatchID, sa.Attempt, wakeT0); err != nil {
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
	if err = f.db.RequeueWake(f.ctx, e.BatchID, first.Attempt, wakeT0); err != nil {
		t.Fatal(err)
	}
	second, err := f.db.StartWake(f.ctx, e.BatchID, at, 100)
	if err != nil || second.Attempt == first.Attempt {
		t.Fatalf("second start = %+v, %v; want a new attempt", second, err)
	}
	if err = f.db.RecordWakeExec(f.ctx, e.BatchID, second.Attempt, "exec-2"); err != nil {
		t.Fatal(err)
	}
	if err = f.db.RequeueWake(f.ctx, e.BatchID, first.Attempt, wakeT0); !errors.Is(err, ErrConflict) {
		t.Fatalf("late requeue = %v; want ErrConflict", err)
	}
	if err = f.db.RecordWakeExec(f.ctx, e.BatchID, first.Attempt, "exec-1"); !errors.Is(err, ErrConflict) {
		t.Fatalf("late exec = %v; want ErrConflict", err)
	}
	if w := f.wake(e.BatchID); w.ExecIdentity != "exec-2" || f.charges() != 1 {
		t.Fatalf("wake exec %q, charges %d; want exec-2 and one charge", w.ExecIdentity, f.charges())
	}
	if err = f.db.MarkWakeSent(f.ctx, e.BatchID, first.Attempt, at, 1, WakePush{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("late send = %v; want ErrConflict", err)
	}
	if w := f.wake(e.BatchID); w.State != WakeStarting || w.SentAt != nil {
		t.Fatalf("wake after a late send = %s, sent %v; want starting, unsent", w.State, w.SentAt)
	}
	if err = f.db.MarkWakeSent(f.ctx, e.BatchID, second.Attempt, at, 1, WakePush{}); err != nil {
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
	if err = f.db.RequeueWake(f.ctx, e.BatchID, first.Attempt, wakeT0); err != nil {
		t.Fatal(err)
	}
	second, err := f.db.StartWake(f.ctx, e.BatchID, at, 100)
	if err != nil {
		t.Fatal(err)
	}
	late := WakeEnd{State: WakeFailed, Error: "exec failed", Unhandled: MemberEventOpen, Refund: true, Attempt: first.Attempt, From: WakeStarting}
	for _, sent := range []bool{false, true} {
		if sent {
			if err = f.db.MarkWakeSent(f.ctx, e.BatchID, second.Attempt, at, 1, WakePush{}); err != nil {
				t.Fatal(err)
			}
			late.From = WakeRunning
		}
		if ended, eerr := f.db.EndWake(f.ctx, e.BatchID, at, late); eerr != nil || ended {
			t.Fatalf("sent %v: late end = %v, %v; want nothing ended", sent, ended, eerr)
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
	if ended, err := f.db.EndWake(f.ctx, e.BatchID, at, WakeEnd{State: WakeDone, Unhandled: MemberEventInbox, Attempt: second.Attempt, From: WakeRunning}); err != nil || !ended {
		t.Fatalf("end of the live try = %v, %v; want ended", ended, err)
	}
}

func TestARecordedStopWinsOverTheEndOrRequeueOfItsTry(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		sent    bool
		charges int
	}{{"end", false, 0}, {"end after the send", true, 1}, {"requeue", false, 0}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			f := newWakeStoreFixture(t)
			e := f.event(f.run, f.run.ID, "own")
			f.closed()
			f.claim(e)
			at := wakeT0.Add(time.Hour)
			start, err := f.db.StartWake(f.ctx, e.BatchID, at, 100)
			if err != nil {
				t.Fatal(err)
			}
			if c.sent {
				if err = f.db.MarkWakeSent(f.ctx, e.BatchID, start.Attempt, at, 1, WakePush{}); err != nil {
					t.Fatal(err)
				}
			}
			if _, err = f.db.CancelMemberWakes(f.ctx, f.member.ID, "you paused your Assistant", at); err != nil {
				t.Fatal(err)
			}
			if c.name == "requeue" {
				err = f.db.RequeueWake(f.ctx, e.BatchID, start.Attempt, at)
			} else {
				_, err = f.db.EndWake(f.ctx, e.BatchID, at, WakeEnd{State: WakeFailed, Error: "exec failed", Unhandled: MemberEventOpen, Attempt: start.Attempt})
			}
			if err != nil {
				t.Fatal(err)
			}
			if w := f.wake(e.BatchID); w.State != WakeCancelled || w.EndReason != "you paused your Assistant" || f.charges() != c.charges {
				t.Fatalf("wake = %s %q, charges %d; want cancelled by the pause with %d", w.State, w.EndReason, f.charges(), c.charges)
			}
			if state, _, _ := f.state(e); state != MemberEventInbox {
				t.Fatalf("event = %s; want the inbox", state)
			}
		})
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
	unbound := record("input:x", "", private.ID)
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

// unplaced records an open event of f's session with no tree, as with
// wakes off, at at.
func (f *wakeFixture) unplaced(request string, at time.Time) *MemberEvent {
	f.t.Helper()
	e := &MemberEvent{MemberID: f.member.ID, NeedKey: domain.InputNeed(f.run.ID, request), Kind: "input", State: MemberEventOpen, RunID: f.run.ID,
		Priority: BlockingPriority, CreatedAt: at}
	if _, err := f.db.RecordMemberEvent(f.ctx, e); err != nil {
		f.t.Fatal(err)
	}
	return e
}

func (f *wakeFixture) batch(id string) *WakeBatch {
	f.t.Helper()
	batches, err := f.db.WakeBatches(f.ctx, f.member.ID)
	if err != nil {
		f.t.Fatal(err)
	}
	for _, b := range batches {
		if b.ID == id {
			return b
		}
	}
	return nil
}

// A batch closes as of its close time, however late it is closed, and
// placing its events in their tree keeps that time and keeps them apart
// from a fresh event of the same tree.
func TestPlacedEventsKeepTheirBatchsCloseTime(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	old := f.unplaced("old", wakeT0)
	restart := wakeT0.Add(24 * time.Hour)
	if _, err := f.db.CloseWakeBatches(f.ctx, restart); err != nil {
		t.Fatal(err)
	}
	closes := wakeT0.Add(BlockingBatchWindow)
	if b := f.batch(old.BatchID); b == nil || b.ClosedAt == nil || !b.ClosedAt.Equal(closes) {
		t.Fatalf("overdue batch closed at the restart = %+v; want closed as of %v", b, closes)
	}
	fresh := &MemberEvent{MemberID: f.member.ID, NeedKey: domain.InputNeed(f.run.ID, "fresh"), Kind: "input", State: MemberEventOpen, RunID: f.run.ID,
		TreeRoot: f.run.ID, Level: "outside", Priority: BlockingPriority, CreatedAt: restart}
	if _, err := f.db.RecordMemberEvent(f.ctx, fresh); err != nil {
		t.Fatal(err)
	}
	if err := f.db.PlaceUnplacedEvents(f.ctx, restart); err != nil {
		t.Fatal(err)
	}
	if _, placed, _ := f.state(old); placed == "" || placed == fresh.BatchID {
		t.Fatalf("old event placed in %q, fresh in %q; want a batch of its own", placed, fresh.BatchID)
	} else if b := f.batch(placed); b == nil || b.State != WakeBatchClosed || b.TreeRoot != f.run.ID || b.ClosedAt == nil || !b.ClosedAt.Equal(closes) {
		t.Fatalf("old event's batch = %+v; want closed as of %v in its tree", b, closes)
	}
	if b := f.batch(fresh.BatchID); b == nil || b.State != WakeBatchOpen || len(b.NeedKeys) != 1 {
		t.Fatalf("fresh event's batch = %+v; want open, holding it alone", b)
	}
}

// Placement that cannot read an event's session tree fails and moves
// nothing.
func TestPlacementKeepsTheBatchWhenTheTreeCannotBeRead(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	a, b := f.unplaced("a", wakeT0), f.unplaced("b", wakeT0.Add(time.Second))
	if _, err := f.db.db.ExecContext(f.ctx, `ALTER TABLE run_children RENAME TO run_children_gone`); err != nil {
		t.Fatal(err)
	}
	if err := f.db.PlaceUnplacedEvents(f.ctx, wakeT0.Add(time.Hour)); err == nil {
		t.Fatal("placement with no session tree to read = nil; want the read error")
	}
	for _, e := range []*MemberEvent{a, b} {
		if state, batch, _ := f.state(e); state != MemberEventOpen || batch != a.BatchID {
			t.Fatalf("event %s = %s in %q; want open in %s", e.NeedKey, state, batch, a.BatchID)
		}
	}
}

// A settled event leaves its batch, by MoveMemberEvent or, for one left
// in a batch with no tree, by placement, so the batch is deleted and the
// event pruned.
func TestASettledEventLeavesItsBatch(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	moved := f.unplaced("moved", wakeT0)
	if ok, err := f.db.MoveMemberEvent(f.ctx, f.member.ID, moved.NeedKey, MemberEventOpen, MemberEventDropped, wakeT0); err != nil || !ok {
		t.Fatalf("move = %v, %v", ok, err)
	}
	if _, batch, _ := f.state(moved); batch != "" {
		t.Fatalf("moved event in %q; want out of its batch", batch)
	}
	left := f.unplaced("left", wakeT0)
	if _, err := f.db.db.ExecContext(f.ctx, `UPDATE member_events SET state = ?, handled_at = ? WHERE id = ?`,
		MemberEventHandled, wakeT0.UnixNano(), left.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.db.PlaceUnplacedEvents(f.ctx, wakeT0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if b := f.batch(left.BatchID); b != nil {
		t.Fatalf("batch of the settled event = %+v; want deleted", b)
	}
	if _, err := f.db.PruneWakes(f.ctx, wakeT0.Add(31*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, e := range []*MemberEvent{moved, left} {
		if _, err := f.db.GetMemberEvent(f.ctx, f.member.ID, e.NeedKey); !errors.Is(err, ErrNotFound) {
			t.Fatalf("settled event %s after the prune = %v; want deleted", e.NeedKey, err)
		}
	}
}

// A claim takes only a closed batch of a session tree whose retry time has
// come, and drops the events of a session the member no longer reaches.
func TestAClaimTakesOnlyADueBatchOfATree(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	treeless := f.unplaced("treeless", wakeT0)
	f.closed()
	if _, err := f.db.ClaimWake(f.ctx, treeless.BatchID, wakeT0.Add(time.Hour)); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim of a batch with no tree = %v; want ErrConflict", err)
	}

	g := newWakeStoreFixture(t)
	e := g.event(g.run, g.run.ID, "own")
	g.closed()
	batch := g.started(e)
	at := wakeT0.Add(time.Hour)
	next := at.Add(time.Hour)
	if _, err := g.db.EndWake(g.ctx, batch, at, WakeEnd{State: WakeFailed, Unhandled: MemberEventOpen, NotBefore: &next, Refund: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := g.db.CloseWakeBatches(g.ctx, next); err != nil {
		t.Fatal(err)
	}
	_, retry, _ := g.state(e)
	if _, err := g.db.ClaimWake(g.ctx, retry, next.Add(-time.Second)); !errors.Is(err, ErrConflict) {
		t.Fatalf("claim before the retry time = %v; want ErrConflict", err)
	}

	h := newWakeStoreFixture(t)
	r := h.event(h.run, h.run.ID, "own")
	h.closed()
	if err := h.db.RevokeWorkspaceGrant(h.ctx, h.ws.ID, h.member.ID, ""); err != nil {
		t.Fatal(err)
	}
	h.claim(r)
	if state, b, _ := h.state(r); state != MemberEventDropped || b != "" {
		t.Fatalf("event of a revoked workspace once claimed = %s in %q; want dropped, out of the batch", state, b)
	}
}

// A release of a hold read before keeps a replacement that differs only
// in its end, and a hold other than a usage limit holds a start whatever
// end it carries.
func TestAHoldIsReleasedOnlyAsItWasRead(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	until := wakeT0.Add(time.Hour)
	hold := WakeHold{Member: f.member.ID, Reason: WakeHoldUsageLimit, Agent: "claude", Error: "rate limited", Since: wakeT0, Until: &until}
	if err := f.db.HoldWakes(f.ctx, hold); err != nil {
		t.Fatal(err)
	}
	read, err := f.db.WakeHold(f.ctx, f.member.ID)
	if err != nil {
		t.Fatal(err)
	}
	later := until.Add(time.Hour)
	hold.Until = &later
	if err = f.db.HoldWakes(f.ctx, hold); err != nil {
		t.Fatal(err)
	}
	if err = f.db.ReleaseWakeHold(f.ctx, read); err != nil {
		t.Fatal(err)
	}
	if h, herr := f.db.WakeHold(f.ctx, f.member.ID); herr != nil || h == nil || h.Until == nil || !h.Until.Equal(later) {
		t.Fatalf("hold = %+v, %v; want the extended hold kept", h, herr)
	}

	for _, reason := range []string{WakeHoldSignedOut, WakeHoldUnsupported} {
		g := newWakeStoreFixture(t)
		past := wakeT0
		if err = g.db.HoldWakes(g.ctx, WakeHold{Member: g.member.ID, Reason: reason, Agent: "claude", Error: "no", Since: wakeT0, Until: &past}); err != nil {
			t.Fatal(err)
		}
		e := g.event(g.run, g.run.ID, "own")
		g.closed()
		g.claim(e)
		var held *WakeHeldError
		if start, err := g.db.StartWake(g.ctx, e.BatchID, wakeT0.Add(time.Hour), 100); !errors.As(err, &held) || held.Cause != WakeHeldHold || start.Started {
			t.Fatalf("%s hold with a past end: start = %+v, %v; want held", reason, start, err)
		}
	}
}

// A stopped wake its member has not seen outlives the prune, with its
// batch and events, whatever its age; once seen it goes.
func TestPruneKeepsAnUnseenStoppedWake(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	e := f.event(f.run, f.run.ID, "own")
	f.closed()
	batch := f.started(e)
	at := wakeT0.Add(time.Hour)
	if err := f.db.MarkWakeSent(f.ctx, batch, f.wake(batch).Attempt, at, 1, WakePush{}); err != nil {
		t.Fatal(err)
	}
	if ended, err := f.db.EndWake(f.ctx, batch, at, WakeEnd{State: WakeStopped, Ended: "cancelled", Reason: "stopped after 3 refusals",
		Unhandled: MemberEventInbox}); err != nil || !ended {
		t.Fatalf("stop = %v, %v", ended, err)
	}
	prune := at.Add(31 * 24 * time.Hour)
	if _, err := f.db.PruneWakes(f.ctx, prune); err != nil {
		t.Fatal(err)
	}
	if w := f.wake(batch); w.State != WakeStopped || f.batch(batch) == nil {
		t.Fatalf("unseen stopped wake after the prune = %+v; want kept with its batch", w)
	}
	if state, b, _ := f.state(e); state != MemberEventInbox || b != batch {
		t.Fatalf("its event = %s in %q; want kept in the inbox, in its batch", state, b)
	}
	if err := f.db.SeeWake(f.ctx, f.member.ID, batch, prune); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.PruneWakes(f.ctx, prune); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.GetWake(f.ctx, batch); !errors.Is(err, ErrNotFound) {
		t.Fatalf("seen stopped wake after the prune = %v; want deleted", err)
	}
}

// A report's need is the session's standing when it was recorded: once the
// session moved on, its event starts no turn and a reading of the session
// retires it.
func TestSupersededReportStartsNoTurn(t *testing.T) {
	t.Parallel()
	f := newWakeStoreFixture(t)
	report := func(run *domain.Run) *MemberEvent {
		t.Helper()
		stamp, err := f.db.UpdateRunStatus(f.ctx, run.ID, domain.RunNeedsAttention, "needs-input: which database?", "", nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		e := &MemberEvent{MemberID: f.member.ID, NeedKey: domain.ReportNeed(run.ID, stamp.StatusSeq), Kind: "report", State: MemberEventOpen,
			RunID: run.ID, TreeRoot: run.ID, Level: "own", Priority: BlockingPriority, CreatedAt: time.Now().UTC(),
			Payload: MemberEventPayload{WorkspaceID: f.ws.ID}}
		if _, err = f.db.RecordMemberEvent(f.ctx, e); err != nil {
			t.Fatal(err)
		}
		return e
	}
	later := time.Now().Add(time.Hour)
	e := report(f.run)
	if _, err := f.db.CloseWakeBatches(f.ctx, later); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.ClaimWake(f.ctx, e.BatchID, later); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.UpdateRunStatus(f.ctx, f.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	start, err := f.db.StartWake(f.ctx, e.BatchID, later, 100)
	if err != nil || start.Started || start.State != WakeSkipped {
		t.Fatalf("start after the session finished = %+v, %v; want skipped, nothing sent", start, err)
	}
	if state, batch, _ := f.state(e); state != MemberEventHandled || batch != "" {
		t.Fatalf("superseded report's event = %s in %q; want handled, out of the batch", state, batch)
	}

	other := mustCreateRun(t, f.db, f.ws.ID, f.member.ID, domain.RunRunning)
	open := report(other)
	if _, err = f.db.UpdateRunStatus(f.ctx, other.ID, domain.RunRunning, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err = f.db.SettleGoneRunNeeds(f.ctx, f.member.ID, other.ID, nil, later); err != nil {
		t.Fatal(err)
	}
	if state, _, _ := f.state(open); state != MemberEventHandled {
		t.Fatalf("a report the session moved past = %s after a reading; want handled", state)
	}
}

// Only a change of status, or of reason while the session needs attention,
// moves a report past. A relabel, a review change, opening the session and
// an activity change raise its status sequence number and leave the report
// open.
func TestOnlyAStatusChangeMovesAReportPast(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		status     domain.RunStatus
		reason     string
		keep       []func(f *wakeFixture, run domain.RunID) error
		past       domain.RunStatus
		pastReason string
	}{
		"finished": {domain.RunCompleted, "", []func(*wakeFixture, domain.RunID) error{
			func(f *wakeFixture, run domain.RunID) error {
				_, err := f.db.UpdateRunStatus(f.ctx, run, domain.RunCompleted, "kept after its retention", "", nil, nil)
				return err
			},
			func(f *wakeFixture, run domain.RunID) error {
				_, _, err := f.db.SetRunReview(f.ctx, run, domain.ReviewLater, domain.ReviewReady)
				return err
			},
			func(f *wakeFixture, run domain.RunID) error {
				_, err := f.db.ClearRunOutcomeUnseen(f.ctx, run, f.member.ID)
				return err
			},
			func(f *wakeFixture, run domain.RunID) error {
				_, err := f.db.ClearRunFinishUnopened(f.ctx, run)
				return err
			},
		}, domain.RunRunning, ""},
		"blocked": {domain.RunNeedsAttention, "blocked: the tests need a database", []func(*wakeFixture, domain.RunID) error{
			func(f *wakeFixture, run domain.RunID) error {
				_, err := f.db.UpdateRunStatus(f.ctx, run, domain.RunNeedsAttention, "blocked: the tests need a database", domain.ActivityWaiting, nil, nil)
				return err
			},
		}, domain.RunRunning, ""},
		"blocked, then a new reason": {domain.RunNeedsAttention, "blocked: the tests need a database", []func(*wakeFixture, domain.RunID) error{
			func(f *wakeFixture, run domain.RunID) error {
				_, err := f.db.UpdateRunStatus(f.ctx, run, domain.RunNeedsAttention, "blocked: the tests need a database", domain.ActivityWaiting, nil, nil)
				return err
			},
		}, domain.RunNeedsAttention, "needs-input: which database?"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newWakeStoreFixture(t)
			stamp, err := f.db.FinishRunReported(f.ctx, f.run.ID, c.status, c.reason, "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			e := &MemberEvent{MemberID: f.member.ID, NeedKey: domain.ReportNeed(f.run.ID, stamp.StatusSeq), Kind: "report", State: MemberEventOpen,
				RunID: f.run.ID, TreeRoot: f.run.ID, Level: "own", Priority: BlockingPriority, CreatedAt: wakeT0,
				Payload: MemberEventPayload{WorkspaceID: f.ws.ID}}
			if _, err = f.db.RecordMemberEvent(f.ctx, e); err != nil {
				t.Fatal(err)
			}
			seq := stamp.StatusSeq
			later := time.Now().Add(time.Hour)
			for i, keep := range c.keep {
				if err = keep(f, f.run.ID); err != nil {
					t.Fatal(err)
				}
				run, gerr := f.db.GetRun(f.ctx, f.run.ID)
				if gerr != nil {
					t.Fatal(gerr)
				}
				if run.StatusSeq <= seq {
					t.Fatalf("change %d left the status sequence number at %d; want above %d", i, run.StatusSeq, seq)
				}
				seq = run.StatusSeq
				if err = f.db.SettleGoneRunNeeds(f.ctx, f.member.ID, f.run.ID, nil, later); err != nil {
					t.Fatal(err)
				}
				if state, _, _ := f.state(e); state != MemberEventOpen {
					t.Fatalf("report after change %d = %s; want open", i, state)
				}
			}
			if _, err = f.db.UpdateRunStatus(f.ctx, f.run.ID, c.past, c.pastReason, "", nil, nil); err != nil {
				t.Fatal(err)
			}
			if err = f.db.SettleGoneRunNeeds(f.ctx, f.member.ID, f.run.ID, nil, later); err != nil {
				t.Fatal(err)
			}
			if state, _, _ := f.state(e); state != MemberEventHandled {
				t.Fatalf("report after a status change = %s; want handled", state)
			}
		})
	}
}

func TestATurnWhoseNeedsWentAfterPackingIsNotSent(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		kind string
		gone func(f *wakeFixture, e *MemberEvent, at time.Time)
	}{
		"report superseded": {"report", func(f *wakeFixture, _ *MemberEvent, _ time.Time) {
			if _, err := f.db.UpdateRunStatus(f.ctx, f.run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
				t.Fatal(err)
			}
		}},
		"request answered": {"input", func(f *wakeFixture, e *MemberEvent, at time.Time) {
			if err := f.db.SettleGoneRunNeeds(f.ctx, f.member.ID, e.RunID, nil, at); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newWakeStoreFixture(t)
			stamp, err := f.db.UpdateRunStatus(f.ctx, f.run.ID, domain.RunNeedsAttention, "needs-input: which database?", "", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			key := domain.ReportNeed(f.run.ID, stamp.StatusSeq)
			if c.kind == "input" {
				key = domain.InputNeed(f.run.ID, "req-1")
			}
			e := &MemberEvent{MemberID: f.member.ID, NeedKey: key, Kind: c.kind, State: MemberEventOpen,
				RunID: f.run.ID, TreeRoot: f.run.ID, Level: "own", Priority: BlockingPriority, CreatedAt: time.Now().UTC(),
				Payload: MemberEventPayload{WorkspaceID: f.ws.ID}}
			if _, err = f.db.RecordMemberEvent(f.ctx, e); err != nil {
				t.Fatal(err)
			}
			later := time.Now().Add(time.Hour)
			if _, err = f.db.CloseWakeBatches(f.ctx, later); err != nil {
				t.Fatal(err)
			}
			if _, err = f.db.ClaimWake(f.ctx, e.BatchID, later); err != nil {
				t.Fatal(err)
			}
			start, err := f.db.StartWake(f.ctx, e.BatchID, later, 100)
			if err != nil || !start.Started {
				t.Fatalf("start = %+v, %v; want started", start, err)
			}
			if _, err = f.db.WakeState(f.ctx, f.member.ID, e.BatchID); err != nil {
				t.Fatal(err)
			}
			c.gone(f, e, later)
			if err = f.db.MarkWakeSent(f.ctx, e.BatchID, start.Attempt, later, 10, WakePush{}); !errors.Is(err, ErrWakeNothingLeft) {
				t.Fatalf("send after the turn's only need went = %v; want ErrWakeNothingLeft", err)
			}
			if w := f.wake(e.BatchID); w.State != WakeSkipped || w.SentAt != nil {
				t.Fatalf("turn after its only need went = %s, sent %v; want skipped, never sent", w.State, w.SentAt)
			}
			use, err := f.db.BudgetUse(f.ctx, f.member.ID, later)
			if err != nil || use.Wakes != 0 {
				t.Fatalf("turns charged = %d, %v; want the charge returned", use.Wakes, err)
			}
		})
	}
}
