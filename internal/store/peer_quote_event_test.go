package store

import (
	"errors"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/memstore"
	"github.com/3xDevOps/cloudfield/internal/peer"
)

func resumeQuoteSession(t *testing.T, db *DB, run *domain.Run) {
	t.Helper()
	now := time.Now().UTC()
	run.Status, run.Activity = domain.RunNeedsAttention, domain.ActivityWaiting
	run.StartedAt, run.FinishedAt, run.StatusChangedAt = &now, nil, &now
	if err := db.ClaimRunSandbox(t.Context(), run); err != nil {
		t.Fatal(err)
	}
}

func TestPeerQuoteSessionEnd(t *testing.T) {
	for _, status := range domain.AllRunStatuses {
		if !status.Terminal() {
			continue
		}
		t.Run(string(status), func(t *testing.T) {
			f := newPeerMemory(t)
			enableTeamForTest(t, f.DB)
			ctx, ws := t.Context(), f.r.Workspace
			run := mustCreateRun(t, f.DB, ws, f.r.To, domain.RunRunning)
			w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
			w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionEnded, RunID: run.ID}
			e := f.share(t, w)
			if _, err := f.DB.UpdateRunStatus(ctx, run.ID, domain.RunNeedsAttention, "", domain.ActivityFinished, nil, nil); err != nil {
				t.Fatal(err)
			}
			if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, e.Version); err != nil || q == nil || q.ID != e.ID {
				t.Fatalf("active preview = %+v, %v", q, err)
			}
			id := f.reserve(t)
			answer, reads := f.lookup(t, id, e.ID)
			if err := f.Finish(ctx, f.b, id, reads, &answer); err != nil {
				t.Fatal(err)
			}
			f.r.Key = "repeat"
			reuse, fresh, err := f.Reserve(ctx, f.b, f.r)
			if err != nil || fresh || reuse.Answer == nil || reuse.ID == id {
				t.Fatalf("reuse = %+v, fresh %t, %v", reuse, fresh, err)
			}
			if _, err := f.DB.UpdateRunStatus(ctx, run.ID, status, "", "", nil, &f.now); err != nil {
				t.Fatal(err)
			}
			f.checkWithdrawn(t, []string{id, reuse.ID})
			resumeQuoteSession(t, f.DB, run)
			if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, e.Version); err != nil || q != nil {
				t.Fatalf("preview = %+v, %v", q, err)
			}
			f.r.Key, f.now = "next", f.now.Add(time.Hour)
			f.lookup(t, f.reserve(t))
		})
	}
}

func TestPeerQuoteSessionEndSetAfterResume(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	ctx, ws := t.Context(), f.r.Workspace
	w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
	w.WorkspaceID = ws
	e := mustPut(t, f.DB, f.r.To, w)
	run := mustCreateRun(t, f.DB, ws, f.r.To, domain.RunInterrupted)
	resumeQuoteSession(t, f.DB, run)
	// Memory versions record milliseconds. Place this edit after the resume.
	time.Sleep(time.Millisecond)
	end := &memstore.UntilEvent{Kind: memstore.UntilSessionEnded, RunID: run.ID}
	_, edited, err := f.DB.EditMemoryEntry(ctx, f.r.To, e.ID, e.Version, memstore.Edit{UntilEvent: end})
	if err != nil {
		t.Fatal(err)
	}
	shared, err := f.DB.SetMemoryShare(ctx, f.r.To, e.ID, memstore.ShareShareable, edited.Version, string(f.bDevice.ID))
	if err != nil {
		t.Fatal(err)
	}
	if q, err := f.policy.PreviewMemory(ctx, f.bDevice, ws, e.ID, shared.Version); err != nil || q == nil {
		t.Fatalf("active preview = %+v, %v", q, err)
	}
}

func TestPeerQuoteSessionMerge(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	ctx, ws := t.Context(), f.r.Workspace
	run := mustCreateRun(t, f.DB, ws, f.r.To, domain.RunRunning)
	w := personWrite(memstore.KindProcedure, f.r.Topic, "Queue")
	w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionMerged, RunID: run.ID}
	e := f.share(t, w)
	id := f.reserve(t)
	answer, reads := f.lookup(t, id, e.ID)
	if _, err := f.DB.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, &f.now); err != nil {
		t.Fatal(err)
	}
	resumeQuoteSession(t, f.DB, run)
	f.lookup(t, id, e.ID)
	if _, err := f.DB.UpdateRunStatus(ctx, run.ID, domain.RunMerged, "", "", nil, &f.now); err != nil {
		t.Fatal(err)
	}
	resumeQuoteSession(t, f.DB, run)
	f.lookup(t, id)
	if err := f.Finish(ctx, f.b, id, reads, &answer); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_answer", 0)
}

func TestPeerQuoteMergeRevokesSavedAnswersWithTeamOff(t *testing.T) {
	f := newPeerFixture(t)
	ctx := t.Context()
	f.DB.SetAssistantMemory(true)
	run := mustCreateRun(t, f.DB, f.r.Workspace, f.r.To, domain.RunRunning)
	w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
	w.WorkspaceID, w.Share = f.r.Workspace, memstore.ShareShareable
	w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionMerged, RunID: run.ID}
	e := mustPut(t, f.DB, f.r.To, w)
	ids := f.derivedAnswers(t, sharedMethod, e.ID, "1")
	if _, err := f.DB.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	f.count(t, "peer_answer", 1)
	if _, err := f.DB.UpdateRunStatus(ctx, run.ID, domain.RunMerged, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	f.checkWithdrawn(t, ids)
}

func TestPeerSuggestionSessionEnd(t *testing.T) {
	f := newPeerMemory(t)
	enableTeamForTest(t, f.DB)
	ctx, ws := t.Context(), f.r.Workspace
	run := mustCreateRun(t, f.DB, ws, f.r.To, domain.RunRunning)
	w := personWrite(memstore.KindContext, f.r.Topic, "Queue")
	w.WorkspaceID = ws
	w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionEnded, RunID: run.ID}
	e := mustPut(t, f.DB, f.r.To, w)
	f.finishEmptySearch(t)
	f.checkSuggestions(t, e)
	if _, err := f.DB.UpdateRunStatus(ctx, run.ID, domain.RunInterrupted, "", "", nil, &f.now); err != nil {
		t.Fatal(err)
	}
	resumeQuoteSession(t, f.DB, run)
	if err := f.policy.ResolveSuggestion(ctx, f.bDevice, ws, e.ID, e.Version, "share"); !errors.Is(err, peer.ErrUnavailable) {
		t.Fatalf("share = %v", err)
	}
	f.checkSuggestions(t)
}

func TestPeerQuoteSessionEndWithTeamOff(t *testing.T) {
	db := openTestDB(t)
	db.SetAssistantMemory(true)
	ctx := t.Context()
	ws, owner := mustCreateWorkspace(t, db).ID, mustCreateMember(t, db).ID
	if err := db.GrantWorkspace(ctx, ws, owner, ""); err != nil {
		t.Fatal(err)
	}
	run := mustCreateRun(t, db, ws, owner, domain.RunRunning)
	w := personWrite(memstore.KindContext, "queue", "Queue")
	w.WorkspaceID = ws
	w.UntilEvent = &memstore.UntilEvent{Kind: memstore.UntilSessionEnded, RunID: run.ID}
	e := mustPut(t, db, owner, w)
	e, err := db.SetMemoryShare(ctx, owner, e.ID, memstore.ShareShareable, e.Version, "phone")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.UpdateRunStatus(ctx, run.ID, domain.RunCompleted, "", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	resumeQuoteSession(t, db, run)
	if n, expiryErr := db.ExpireMemory(ctx, time.Now()); expiryErr != nil || n != 0 {
		t.Fatalf("expired = %d, %v", n, expiryErr)
	}
	got, err := db.SharedMemoryEntries(ctx, owner, ws, memstore.SharedQuery{})
	if err != nil || len(got) != 1 || got[0].ID != e.ID || got[0].Version != e.Version {
		t.Fatalf("shared memory = %+v, %v", got, err)
	}
	checkPeerOff(t, db)
}
