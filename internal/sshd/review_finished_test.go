package sshd

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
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

	// changes gets a message after the check, so it now warns.
	mail(sender, changes)
	ids := []string{string(clean.ID), string(changes.ID), string(later.ID), string(warned.ID), string(unpublished.ID), string(theirs.ID)}
	done := rows(call(protocol.RunReviewFinishedParams{Close: ids, Acknowledge: []string{string(unpublished.ID)}}))
	for _, id := range []domain.RunID{clean.ID, later.ID, unpublished.ID} {
		if row := done[id]; !row.Closed || row.Error != nil {
			t.Errorf("%s was not closed: %+v", id, row)
		}
	}
	for id, want := range map[domain.RunID]string{changes.ID: "has a close warning", warned.ID: "has a close warning", theirs.ID: "is not yours"} {
		if row := done[id]; row.Closed || row.Error == nil || !strings.Contains(row.Error.Message, want) {
			t.Errorf("%s = %+v, want not closed with %q", id, row, want)
		}
	}
	var closed []string
	for _, c := range e.runs.Calls() {
		if strings.HasPrefix(c, "review-finished:") {
			closed = append(closed, c)
		}
	}
	want := []string{"review-finished:" + string(clean.ID) + ":" + string(e.member.ID), "review-finished:" + string(later.ID) + ":" + string(e.member.ID),
		"review-finished:" + string(unpublished.ID) + ":" + string(e.member.ID)}
	if !slices.Equal(closed, want) {
		t.Fatalf("closed %v, want %v", closed, want)
	}
}
