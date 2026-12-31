package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/scheduler"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// Mark all complete takes only the caller's own sessions in Finished:
// review, leaves out a warned one unless acknowledged, and checks each
// again when it closes: one that changed since is reported, not closed.
func TestRunReviewFinishedClosesOwnCleanSessions(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	_, teammate := addMember(t, e, "teammate", domain.RoleCollaborator, false)
	newRun := func(title string, owner domain.MemberID, mod func(*domain.Run)) *domain.Run {
		r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: owner, Task: title, Title: title, Harness: "claude",
			Mode: domain.LaunchTUI, Status: domain.RunCompleted, Review: domain.ReviewReady}
		if mod != nil {
			mod(r)
		}
		if err := e.db.CreateRun(ctx, r); err != nil {
			t.Fatal(err)
		}
		if r.Activity != "" {
			if _, err := e.db.UpdateRunStatus(ctx, r.ID, r.Status, "agent reported success", r.Activity, nil, nil); err != nil {
				t.Fatal(err)
			}
		}
		if _, _, err := e.db.SetRunReview(ctx, r.ID, r.Review, ""); err != nil {
			t.Fatal(err)
		}
		return r
	}
	mail := func(from, to *domain.Run) {
		if err := e.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: from.ID, ToRun: to.ID, Body: "hi",
			Kind: store.RunMessageKindMessage, CreatedAt: time.Now()}, 100); err != nil {
			t.Fatal(err)
		}
	}
	clean := newRun("clean", e.member.ID, nil)
	changes := newRun("changes", e.member.ID, nil)
	later := newRun("later", e.member.ID, func(r *domain.Run) {
		r.Status, r.Activity, r.Review = domain.RunNeedsAttention, domain.ActivityFinished, domain.ReviewLater
	})
	warned := newRun("warned", e.member.ID, nil)
	unpublished := newRun("unpublished", e.member.ID, nil)
	theirs := newRun("theirs", teammate.ID, nil)
	newRun("accepted", e.member.ID, func(r *domain.Run) { r.Review = domain.ReviewAccepted })
	sender := newRun("sender", e.member.ID, func(r *domain.Run) { r.Status, r.Review = domain.RunRunning, "" })
	mail(sender, warned)
	e.runs.mu.Lock()
	e.runs.refusals = map[domain.RunID][]protocol.PublishRefusal{unpublished.ID: {{Branch: "feature", Kept: true, Error: "push refused"}}}
	e.runs.mu.Unlock()

	call := func(p protocol.RunReviewFinishedParams) protocol.RunReviewFinishedResult {
		t.Helper()
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		res, perr := e.srv.runReviewFinished(ctx, e.member.ID, raw)
		if perr != nil {
			t.Fatalf("run.review_finished %+v: %v", p, perr)
		}
		return res.(protocol.RunReviewFinishedResult)
	}
	rows := func(res protocol.RunReviewFinishedResult) map[domain.RunID]protocol.RunReviewFinished {
		out := map[domain.RunID]protocol.RunReviewFinished{}
		for _, row := range res.Runs {
			out[domain.RunID(row.RunID)] = row
		}
		return out
	}

	check := call(protocol.RunReviewFinishedParams{WorkspaceID: string(e.ws.ID)})
	got := rows(check)
	if check.Others != 1 || len(got) != 5 {
		t.Fatalf("check = %d own %v, %d others; want 5 own and the teammate's counted", len(got), got, check.Others)
	}
	if _, ok := got[theirs.ID]; ok {
		t.Fatal("the teammate's session was offered")
	}
	for _, id := range []domain.RunID{clean.ID, changes.ID, later.ID} {
		if row := got[id]; len(row.Warnings) != 0 || row.Error != nil {
			t.Fatalf("%s should be clean: %+v", id, row)
		}
	}
	if w := got[warned.ID].Warnings; len(w) != 1 || w[0].Kind != protocol.CloseWarningMessages {
		t.Fatalf("warned = %+v, want its unread message", w)
	}
	if w := got[unpublished.ID].Warnings; len(w) != 1 || w[0].Kind != protocol.CloseWarningUnpublished ||
		w[0].Detail != "Checkout kept for branch feature: push refused. Resume the session to save what it holds, or discard it and lose that work" {
		t.Fatalf("unpublished = %+v, want its kept checkout", w)
	}

	if row := got[clean.ID]; row.StatusSeq == 0 || row.Title != "clean" {
		t.Fatalf("clean = %+v, want its title and status_seq", row)
	}

	// The scheduler's locked check: a live run whose review the close does
	// not take is refused; confirmed is asked with whether it is paused.
	var closed []domain.RunID
	pausedAtLock := map[domain.RunID]bool{}
	e.runs.mu.Lock()
	e.runs.reviewFinished = func(id domain.RunID, awaiting []domain.RunReview, confirmed func(bool) error) (*domain.Run, error) {
		r, err := e.db.GetRun(ctx, id)
		if err != nil {
			return nil, err
		}
		if r.Status.Live() && !slices.Contains(awaiting, r.Review) {
			return nil, fmt.Errorf("%w: session %s", scheduler.ErrReviewNotReported, id)
		}
		if cerr := confirmed(pausedAtLock[id]); cerr != nil {
			return nil, cerr
		}
		closed = append(closed, id)
		if r.Status.Live() {
			return r, nil
		}
		r.Review = domain.ReviewAccepted
		return r, nil
	}
	e.runs.mu.Unlock()
	shown := func(id domain.RunID, acknowledge ...string) protocol.ReviewFinishedClose {
		return protocol.ReviewFinishedClose{RunID: string(id), StatusSeq: got[id].StatusSeq, Acknowledge: acknowledge}
	}

	// changes gets a message after the check, so it now warns; warned's
	// warning is not the kind acknowledged; again reports success again,
	// and paused is paused as it closes.
	again := newRun("again", e.member.ID, func(r *domain.Run) {
		r.Status, r.Activity = domain.RunNeedsAttention, domain.ActivityFinished
	})
	paused := newRun("paused", e.member.ID, nil)
	got = rows(call(protocol.RunReviewFinishedParams{WorkspaceID: string(e.ws.ID)}))
	mail(sender, changes)
	if _, err := e.db.UpdateRunStatus(ctx, again.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
		t.Fatal(err)
	}
	pausedAtLock[paused.ID] = true
	done := rows(call(protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{
		shown(clean.ID), shown(changes.ID), shown(later.ID), shown(warned.ID, protocol.CloseWarningProtected),
		shown(unpublished.ID, protocol.CloseWarningUnpublished), {RunID: string(theirs.ID), Acknowledge: []string{protocol.CloseWarningMessages}},
		shown(again.ID), shown(paused.ID),
	}}))
	for _, id := range []domain.RunID{clean.ID, later.ID, unpublished.ID} {
		if row := done[id]; !row.Closed || row.Error != nil {
			t.Errorf("%s was not closed: %+v", id, row)
		}
	}
	if !done[later.ID].Ending || done[clean.ID].Ending {
		t.Errorf("ending: later %v, clean %v; want only the live one still ending", done[later.ID].Ending, done[clean.ID].Ending)
	}
	for id, want := range map[domain.RunID]string{changes.ID: "has a close warning", warned.ID: "has a close warning", theirs.ID: "is not yours",
		again.ID: "changed after it was checked", paused.ID: "it is paused"} {
		if row := done[id]; row.Closed || row.Error == nil || !strings.Contains(row.Error.Message, want) {
			t.Errorf("%s = %+v, want not closed with %q", id, row, want)
		}
	}
	if row := done[theirs.ID]; row.Title != "" || len(row.Warnings) != 0 || row.WorkspaceID != "" {
		t.Errorf("a teammate's session returned %+v, want only its id and the refusal", row)
	}
	if want := []domain.RunID{clean.ID, later.ID, unpublished.ID}; !slices.Equal(closed, want) {
		t.Fatalf("closed %v, want %v", closed, want)
	}

	// A connector without control completes no live session put off for
	// later: that ends a live run, as a single Mark complete refuses it.
	deferred := newRun("deferred", e.member.ID, func(r *domain.Run) {
		r.Status, r.Activity, r.Review = domain.RunNeedsAttention, domain.ActivityFinished, domain.ReviewLater
	})
	got = rows(call(protocol.RunReviewFinishedParams{WorkspaceID: string(e.ws.ID)}))
	connector := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID, connector: "conn-1", connectorClient: "ChatGPT",
		scopes: []string{ConnectorScopeRead, ConnectorScopeWrite}})
	res, perr := e.srv.runReviewFinished(connector, e.member.ID, json.RawMessage(`{"close":[{"run_id":"`+string(deferred.ID)+`","status_seq":`+fmt.Sprint(got[deferred.ID].StatusSeq)+`}]}`))
	if perr != nil {
		t.Fatal(perr)
	}
	if row := res.(protocol.RunReviewFinishedResult).Runs[0]; row.Closed || row.Error == nil || !strings.Contains(row.Error.Message, ConnectorScopeControl) {
		t.Fatalf("connector without control = %+v, want refused for the control scope", row)
	}

	// A failed read of the unpublished branches is the row's error, so the
	// session is left out and not closed.
	e.runs.mu.Lock()
	e.runs.refusalsErr = errors.New("database is locked")
	e.runs.mu.Unlock()
	if row := rows(call(protocol.RunReviewFinishedParams{WorkspaceID: string(e.ws.ID)}))[deferred.ID]; row.Error == nil || !strings.Contains(row.Error.Message, "database is locked") {
		t.Fatalf("check with an unreadable refusal = %+v, want its error", row)
	}
	if row := rows(call(protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{shown(deferred.ID)}}))[deferred.ID]; row.Closed || row.Error == nil {
		t.Fatalf("close with an unreadable refusal = %+v, want not closed", row)
	}
}

func finishedRun(t *testing.T, e *testEnv, title string, owner domain.MemberID, live bool) *domain.Run {
	t.Helper()
	r := &domain.Run{WorkspaceID: e.ws.ID, MemberID: owner, Task: title, Title: title, Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunCompleted}
	if err := e.db.CreateRun(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	if live {
		if _, err := e.db.UpdateRunStatus(t.Context(), r.ID, domain.RunNeedsAttention, "agent reported success", domain.ActivityFinished, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := e.db.SetRunReview(t.Context(), r.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	r, err := e.db.GetRun(t.Context(), r.ID)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func reviewFinishedCall(t *testing.T, e *testEnv, p protocol.RunReviewFinishedParams) map[domain.RunID]protocol.RunReviewFinished {
	t.Helper()
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	res, perr := e.srv.runReviewFinished(t.Context(), e.member.ID, raw)
	if perr != nil {
		t.Fatalf("run.review_finished %+v: %v", p, perr)
	}
	out := map[domain.RunID]protocol.RunReviewFinished{}
	for _, row := range res.(protocol.RunReviewFinishedResult).Runs {
		out[domain.RunID(row.RunID)] = row
	}
	return out
}

// An acknowledgement covers the warnings shown, not one of the same kind
// that grew after the check.
func TestRunReviewFinishedAcknowledgesWhatWasShown(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	warned := finishedRun(t, e, "warned", e.member.ID, false)
	sender := finishedRun(t, e, "sender", e.member.ID, true)
	mail := func() {
		if err := e.db.AppendRunMessage(ctx, &store.RunMessage{WorkspaceID: e.ws.ID, FromRun: sender.ID, ToRun: warned.ID, Body: "hi",
			Kind: store.RunMessageKindMessage, CreatedAt: time.Now()}, 100); err != nil {
			t.Fatal(err)
		}
	}
	mail()
	row := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[warned.ID]
	if !slices.Equal(row.Acknowledge, []string{"messages#1"}) {
		t.Fatalf("acknowledge = %q, want the one message shown", row.Acknowledge)
	}
	mail()
	done := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{row.Shown(true)}})[warned.ID]
	if done.Closed || done.Error == nil || !strings.Contains(done.Error.Message, "2 messages") {
		t.Fatalf("close after a second message = %+v, want refused with it", done)
	}
}

// A session handed to a teammate as it closes comes back with its id and
// the refusal only.
func TestRunReviewFinishedHandedOffAtTheLock(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	_, teammate := addMember(t, e, "teammate", domain.RoleCollaborator, false)
	run := finishedRun(t, e, "handed off", e.member.ID, false)
	e.runs.mu.Lock()
	e.runs.reviewFinished = func(id domain.RunID, _ []domain.RunReview, confirmed func(bool) error) (*domain.Run, error) {
		if err := e.db.TransferRun(ctx, id, teammate.ID); err != nil {
			return nil, err
		}
		return nil, confirmed(false)
	}
	e.runs.mu.Unlock()
	row := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[run.ID]
	done := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{row.Shown(false)}})[run.ID]
	if done.Closed || done.Error == nil || !strings.Contains(done.Error.Message, "is not yours") {
		t.Fatalf("close of a session handed off = %+v, want refused as not yours", done)
	}
	if done.Title != "" || done.WorkspaceID != "" || done.StatusSeq != 0 || len(done.Warnings) != 0 || len(done.Acknowledge) != 0 {
		t.Fatalf("handed-off session returned %+v, want only its id and the refusal", done)
	}
}

func TestRunReviewFinishedReadyOnlyExcludesSessionsWithRequests(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	_, teammate := addMember(t, e, "teammate", domain.RoleCollaborator, false)
	plain := finishedRun(t, e, "plain", e.member.ID, true)
	asked := finishedRun(t, e, "asked", e.member.ID, true)
	if err := e.store.CreateRoomMessage(ctx, &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: asked.ID, ActorID: teammate.ID,
		Kind: store.RoomMessageQuestion, Body: "Is the migration safe?", IdempotencyKey: "q"}); err != nil {
		t.Fatal(err)
	}
	listed := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})
	if listed[plain.ID].Kind != "" || listed[asked.ID].Kind != protocol.AttentionKindRoomQuestion {
		t.Fatalf("attention.list = %+v, want only the room question", listed)
	}
	got := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{ReadyOnly: true})
	if _, ok := got[plain.ID]; !ok || len(got) != 1 {
		t.Fatalf("ready_only = %+v, want only %s", got, plain.ID)
	}
}

// A session whose close was accepted stays live, finished and awaiting
// review in its row until its end writes the status. While it ends, the
// check and Needs you leave it out and a second close does not try it; once
// its end is gone without a status, it is offered again.
func TestRunReviewFinishedLeavesOutAnEndingSession(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	run := finishedRun(t, e, "ending", e.member.ID, true)
	tried := 0
	e.runs.mu.Lock()
	e.runs.reviewFinished = func(id domain.RunID, _ []domain.RunReview, confirmed func(bool) error) (*domain.Run, error) {
		if err := confirmed(false); err != nil {
			return nil, err
		}
		tried++
		// As the scheduler does: the end is recorded, its row not yet written.
		e.runs.noSandbox(id, scheduler.SandboxState{State: protocol.SandboxEnding, Step: protocol.SandboxStepSave})
		return e.db.GetRun(ctx, id)
	}
	e.runs.mu.Unlock()

	shown := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[run.ID]
	first := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{shown.Shown(false)}})
	if row := first[run.ID]; !row.Closed || !row.Ending || tried != 1 {
		t.Fatalf("first close = %+v after %d tries, want closed and still ending", row, tried)
	}

	if got := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{}); len(got) != 0 {
		t.Fatalf("check while ending = %+v, want none", got)
	}
	if got := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{ReadyOnly: true}); len(got) != 0 {
		t.Fatalf("ready_only check while ending = %+v, want none", got)
	}
	if item, ok := attentionItems(t, e, e.member.ID, protocol.AttentionListParams{})[run.ID]; ok {
		t.Fatalf("attention.list while ending = %+v, want no row", item)
	}
	again := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{shown.Shown(false)}})
	want := fmt.Sprintf("session %s is no longer in Finished: review; it is closing", run.ID)
	if row := again[run.ID]; row.Closed || row.Error == nil || row.Error.Message != want || tried != 1 {
		t.Fatalf("second close = %+v after %d tries, want %q and no try", row, tried, want)
	}

	e.runs.mu.Lock()
	delete(e.runs.sandboxes, run.ID)
	e.runs.mu.Unlock()
	if _, ok := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})[run.ID]; !ok {
		t.Fatal("a session whose end is gone, still awaiting review, was not offered again")
	}

}

// A connector's bulk close records each session it named as run.review
// records one: the session, its workspace and the outcome, with no entry
// for the call itself. A check records the call alone.
func TestRunReviewFinishedAuditsEachSession(t *testing.T) {
	e := newTestEnv(t, nil)
	ctx := t.Context()
	_, teammate := addMember(t, e, "teammate", domain.RoleCollaborator, false)
	other := &domain.Workspace{Name: "other", BaseBranch: "main", OwnerID: e.member.ID}
	if err := e.db.CreateWorkspace(ctx, other); err != nil {
		t.Fatal(err)
	}
	first := finishedRun(t, e, "first", e.member.ID, false)
	second := &domain.Run{WorkspaceID: other.ID, MemberID: e.member.ID, Task: "second", Harness: "claude",
		Mode: domain.LaunchTUI, Status: domain.RunCompleted}
	if err := e.db.CreateRun(ctx, second); err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.db.SetRunReview(ctx, second.ID, domain.ReviewReady, ""); err != nil {
		t.Fatal(err)
	}
	theirs := finishedRun(t, e, "theirs", teammate.ID, false)
	shown := reviewFinishedCall(t, e, protocol.RunReviewFinishedParams{})
	if shown[second.ID].WorkspaceID != string(other.ID) {
		t.Fatalf("second = %+v, want it in the other workspace", shown[second.ID])
	}

	connector := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: e.member.ID, connector: "conn-1", connectorClient: "ChatGPT",
		scopes: []string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl}})
	if _, perr := e.srv.dispatch(connector, e.member.ID, protocol.MethodRunReviewFinished, json.RawMessage(`{}`)); perr != nil {
		t.Fatal(perr)
	}
	raw, err := json.Marshal(protocol.RunReviewFinishedParams{Close: []protocol.ReviewFinishedClose{
		shown[first.ID].Shown(false), shown[second.ID].Shown(false), {RunID: string(theirs.ID)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, perr := e.srv.dispatch(connector, e.member.ID, protocol.MethodRunReviewFinished, raw); perr != nil {
		t.Fatal(perr)
	}
	entries, err := e.db.ListAudit(ctx, store.AuditQuery{ConnectorID: "conn-1", Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	type entry struct{ target, workspace, via string }
	got := map[entry]int{}
	for _, a := range entries {
		if a.Method != protocol.MethodRunReviewFinished || a.Member != e.member.ID {
			t.Fatalf("entry %+v, want %s by the member", a, protocol.MethodRunReviewFinished)
		}
		if a.Target == "" {
			// The check's entry, as it was recorded before.
			a.WorkspaceID = ""
		}
		got[entry{a.Target, a.WorkspaceID, a.Via}] = a.Code
	}
	want := map[entry]int{
		{"", "", ViaConnector}:                              0,
		{string(first.ID), string(e.ws.ID), ViaConnector}:   0,
		{string(second.ID), string(other.ID), ViaConnector}: 0,
		{string(theirs.ID), string(e.ws.ID), ViaConnector}:  protocol.CodeDenied,
	}
	if len(entries) != len(want) || !maps.Equal(got, want) {
		t.Fatalf("audit = %v (%d entries), want %v", got, len(entries), want)
	}
}

func TestProtectedReviewDenial(t *testing.T) {
	e := newTestEnv(t, nil)
	_, teammate := addMember(t, e, "teammate", domain.RoleCollaborator, false)
	if err := e.store.SetRunProtected(t.Context(), e.run.ID, true); err != nil {
		t.Fatal(err)
	}
	check := func(action, want string) {
		t.Helper()
		params, err := json.Marshal(protocol.RunReviewParams{RunID: string(e.run.ID), Action: action})
		if err != nil {
			t.Fatal(err)
		}
		_, perr := e.srv.Local(teammate.ID).Call(t.Context(), protocol.MethodRunReview, params)
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, want) {
			t.Fatalf("review %s refusal = %v, want %q", action, perr, want)
		}
	}
	for _, action := range []string{protocol.RunReviewComplete, protocol.RunReviewLater, protocol.RunReviewNotYet} {
		check(action, "may change its review status")
	}
	if err := e.store.SetRunProtected(t.Context(), e.run.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := e.store.SetWorkspaceSteerOthers(t.Context(), e.ws.ID, domain.SteerOthersAdminsOnly); err != nil {
		t.Fatal(err)
	}
	check(protocol.RunReviewLater, "workspace restricts review of others' sessions to their owner and admins")
}
