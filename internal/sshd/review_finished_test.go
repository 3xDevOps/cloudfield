package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/scheduler"
	"github.com/3xDevOps/cloudfield/internal/store"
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
		w[0].Detail != "Checkout kept for branch feature: push refused" {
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
