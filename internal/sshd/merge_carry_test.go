package sshd

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/control"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// startedRuns records the sessions a carry service starts.
type startedRuns struct{ started chan domain.RunID }

func (s startedRuns) StartAgain(_ context.Context, run domain.RunID) error {
	s.started <- run
	return nil
}

// waitingReads counts the reads of waiting carry requests.
type waitingReads struct {
	store.CarryStore
	reads atomic.Int32
}

func (w *waitingReads) WaitingCarryRequestsOf(ctx context.Context, run domain.RunID) ([]store.CarryRequest, error) {
	w.reads.Add(1)
	return w.CarryStore.WaitingCarryRequestsOf(ctx, run)
}

type mergedHold struct {
	e        *testEnv
	svc      *carry.Service
	reads    *waitingReads
	started  startedRuns
	run      *domain.Run
	request  string
	absorbed *domain.Member
	survivor *domain.Member
}

// mergeHeld merges a member whose held carried session waits on its start
// request into a tailnet member, with assistant-carry-answers on as on is.
func mergeHeld(t *testing.T, on bool) *mergedHold {
	t.Helper()
	ctx := t.Context()
	e, whois := mergeEnv(t, func(cfg *Config) {
		cfg.Control = control.New(control.Config{})
		if on {
			cfg.CarryAnswersOn = func(context.Context) bool { return true }
		}
	})
	absorbedKey, absorbed := addMember(t, e, "Vi", domain.RoleCollaborator, false)
	vi := controlAs(t, e, absorbedKey)
	survivor := addTailnetMember(t, e, "tina@example.com", domain.RoleCollaborator)
	tc := tailnetDial(t, e, whois, survivor.TailnetLogin)
	h := &mergedHold{e: e, reads: &waitingReads{CarryStore: e.db}, started: startedRuns{started: make(chan domain.RunID, 1)}, absorbed: absorbed, survivor: survivor}
	h.run = &domain.Run{WorkspaceID: e.ws.ID, MemberID: absorbed.ID, Task: "t", Harness: "claude", Mode: domain.LaunchTUI, Status: domain.RunNeedsAttention}
	if err := e.store.CreateRun(ctx, h.run); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetRunSandboxReleased(ctx, h.run.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	h.svc = carry.NewService(h.reads, &carrytest.Marks{}, &carrytest.Sink{})
	h.svc.SetSessions(carrySessions{Sessions: &carrytest.Sessions{Read: e.db.GetRun}, runs: e.runs})
	h.svc.SetStarter(h.started)
	e.srv.cfg.Carry = h.svc
	var err error
	if h.request, err = h.svc.RequestStart(ctx, *h.run, reason.LFS); err != nil {
		t.Fatal(err)
	}
	refusal := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
	if _, err = e.db.UpdateRunStatus(ctx, h.run.ID, domain.RunNeedsAttention, refusal, domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.reads.reads.Store(0)
	if _, err = mergeAccept(vi, mustPropose(t, tc, mergeStart(t, vi), string(survivor.ID)), false); err != nil {
		t.Fatalf("accept: %v", err)
	}
	return h
}

// shownTo is the members run's pending inputs show request id to.
func shownTo(e *testEnv, run domain.RunID, id string) []domain.MemberID {
	var to []domain.MemberID
	for _, in := range e.runs.PendingInputs(run) {
		if in.ID == id {
			to = append(to, in.For)
		}
	}
	return to
}

// After a merge, a held session's waiting start request is the surviving
// member's: their Needs you holds it, since the session was held, as the
// session's one item; the absorbed member's is gone; and their allow
// starts the session.
func TestAMergeShowsAWaitingStartRequestToTheSessionsOwnerNow(t *testing.T) {
	h := mergeHeld(t, true)
	ctx := t.Context()
	if to := shownTo(h.e, h.run.ID, h.request); len(to) != 1 || to[0] != h.survivor.ID {
		t.Fatalf("the start request is shown to %v; want the surviving member only", to)
	}
	waiting, err := h.svc.Get(ctx, h.request)
	if err != nil {
		t.Fatal(err)
	}
	item, ok := attentionItems(t, h.e, h.survivor.ID, protocol.AttentionListParams{})[h.run.ID]
	if !ok || item.Request == nil || item.Request.ID != h.request || !item.Request.Carry || item.Request.Title == "" || item.Since != since(&waiting.CreatedAt) {
		t.Fatalf("the surviving member's Needs you item = %+v (shown %v); want the start request %s waiting since %s", item, ok, h.request, since(&waiting.CreatedAt))
	}
	raw, _ := json.Marshal(protocol.RunInputRespondParams{RunID: string(h.run.ID), RequestID: h.request, OptionID: domain.SudoAllow})
	answerCtx := context.WithValue(ctx, connIdentityKey{}, connIdentity{member: h.survivor.ID, device: "dev-laptop"})
	if _, perr := h.e.srv.dispatch(answerCtx, h.survivor.ID, protocol.MethodRunInputRespond, raw); perr != nil {
		t.Fatalf("the surviving member allows the start: %v", perr)
	}
	select {
	case started := <-h.started.started:
		if started != h.run.ID {
			t.Fatalf("the allow started %s; want %s", started, h.run.ID)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the surviving member's allow started nothing")
	}
}

// With assistant-carry-answers off, a merge reads no carry request; the
// session's owner, whom no start request waits on, has its status as its
// item.
func TestAMergeWithCarryAnswersOffReadsNoCarryRequest(t *testing.T) {
	h := mergeHeld(t, false)
	if n := h.reads.reads.Load(); n != 0 {
		t.Fatalf("the merge read the waiting carry requests %d times; want none", n)
	}
	if to := shownTo(h.e, h.run.ID, h.request); len(to) != 1 || to[0] != h.absorbed.ID {
		t.Fatalf("the start request is shown to %v; want it left as it was", to)
	}
	if item, ok := attentionItems(t, h.e, h.survivor.ID, protocol.AttentionListParams{})[h.run.ID]; !ok || item.Request != nil || item.Kind != protocol.AttentionKindNeedsInput {
		t.Fatalf("the surviving member's Needs you item = %+v (shown %v); want the session's status", item, ok)
	}
}
