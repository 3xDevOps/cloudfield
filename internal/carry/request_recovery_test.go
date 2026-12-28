package carry_test

import (
	"context"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/carry"
	"github.com/cloudfield-ai/cloudfield/internal/carry/carrytest"
	"github.com/cloudfield-ai/cloudfield/internal/carry/reason"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
)

// beforeShow runs before, once, ahead of the next ShowRequest.
type beforeShow struct {
	*carrytest.Sessions
	before func()
}

func (b *beforeShow) ShowRequest(ctx context.Context, run domain.RunID, id, title string, to domain.MemberID, since time.Time) error {
	if f := b.before; f != nil {
		b.before = nil
		f()
	}
	return b.Sessions.ShowRequest(ctx, run, id, title, to, since)
}

// heldRun holds a carried session of f's owner for them, as a start that
// cannot be carried does, and returns its row.
func heldRun(t *testing.T, f *fixture) *domain.Run {
	t.Helper()
	ctx := context.Background()
	r := f.confined(t, f.owner.ID)
	held := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
	if _, err := f.db.HoldRunForOwner(ctx, r.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, string(reason.LFS)); err != nil {
		t.Fatal(err)
	}
	row, err := f.db.GetRun(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.now = time.Now()
	return row
}

// TestARequestWithdrawnBeforeItIsShownStaysHidden: a request withdrawn
// after it was read to be shown, before its item was, is not left shown,
// when the server shows waiting requests again and when it is raised.
func TestARequestWithdrawnBeforeItIsShownStaysHidden(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.svc.SetStarter(&starts{})
	r := heldRun(t, f)
	id, err := f.svc.RequestStart(ctx, *r, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.sessions.HideRequest(ctx, r.ID, id); err != nil {
		t.Fatal(err)
	}
	withdraw := func() {
		if werr := f.svc.WithdrawStarts(ctx, r.ID); werr != nil {
			t.Error(werr)
		}
	}
	shows := &beforeShow{Sessions: f.sessions, before: withdraw}
	f.svc.SetSessions(shows)
	if err = f.svc.ShowWaiting(ctx); err != nil {
		t.Fatal(err)
	}
	if _, shown := f.sessions.Shown()[id]; shown {
		t.Fatal("a request withdrawn while the server showed waiting requests again is shown")
	}
	shows.before = withdraw
	again, err := f.svc.RequestStart(ctx, *r, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if _, shown := f.sessions.Shown()[again]; shown {
		t.Fatal("a request withdrawn while it was raised is shown")
	}
}

// TestRecoveryStartsAHeldSessionItsOwnerAllowed: after a restart, a held
// session whose owner allowed its start within the hour, and whose start
// did not take it, is started once, through that allowance, and asked
// about no more, also after a second restart in the hour; past the hour
// its owner is asked again; one they kept stopped is neither started nor
// asked about again.
func TestRecoveryStartsAHeldSessionItsOwnerAllowed(t *testing.T) {
	ctx := context.Background()
	answered := func(t *testing.T, allow bool) (*fixture, *domain.Run, string) {
		t.Helper()
		f := newFixture(t)
		f.svc.SetStarter(&starts{})
		r := heldRun(t, f)
		id, err := f.svc.RequestStart(ctx, *r, reason.LFS)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.svc.Decide(ctx, r.ID, id, allow, person(f.owner)); err != nil {
			t.Fatal(err)
		}
		return f, r, id
	}
	afterRestart := func(t *testing.T, f *fixture, r *domain.Run) ([]domain.RunID, []carry.Request) {
		t.Helper()
		restarted := &starts{}
		f.svc.SetStarter(restarted)
		if err := f.svc.RequestHeldStart(ctx, *r); err != nil {
			t.Fatal(err)
		}
		waiting, err := f.svc.Waiting(ctx, r.ID)
		if err != nil {
			t.Fatal(err)
		}
		return restarted.runs, waiting
	}

	t.Run("allowed within the hour", func(t *testing.T) {
		f, r, id := answered(t, true)
		started, waiting := afterRestart(t, f, r)
		if len(started) != 1 || started[0] != r.ID || len(waiting) != 0 {
			t.Fatalf("recovery started %v and left %+v waiting; want the session started and nothing asked", started, waiting)
		}
		if ok, err := f.svc.TakeStart(ctx, r.ID); err != nil || !ok {
			t.Fatalf("the start recovery made takes the allowance: %v, %v", ok, err)
		}
		if took, err := f.svc.Get(ctx, id); err != nil || took.State != carry.RequestDone || took.DecidedBy != f.owner.ID || took.DecidedDevice != "dev-laptop" {
			t.Fatalf("the allowance taken = %+v, %v; want the owner's answer from their device, done", took, err)
		}
		started, waiting = afterRestart(t, f, r)
		if len(started) != 0 || len(waiting) != 0 {
			t.Fatalf("a second restart in the hour started %v and left %+v waiting; want neither", started, waiting)
		}
		if ok, err := f.svc.TakeStart(ctx, r.ID); err != nil || ok {
			t.Fatalf("a second start took an allowance: %v, %v", ok, err)
		}
	})
	t.Run("allowed past the hour", func(t *testing.T) {
		f, r, id := answered(t, true)
		f.now = f.now.Add(2 * time.Hour)
		started, waiting := afterRestart(t, f, r)
		if len(started) != 0 || len(waiting) != 1 || waiting[0].ID == id || waiting[0].Kind != carry.RequestStart {
			t.Fatalf("recovery started %v and left %+v waiting; want no start and a new request to start the session", started, waiting)
		}
	})
	t.Run("kept stopped", func(t *testing.T) {
		f, r, _ := answered(t, false)
		started, waiting := afterRestart(t, f, r)
		if len(started) != 0 || len(waiting) != 0 {
			t.Fatalf("recovery started %v and left %+v waiting; want neither", started, waiting)
		}
	})
}

// TestADenialOfAReusedStartRequestHoldsAfterARestart: a held start retried
// with its request still waiting reuses that request; when its owner keeps
// it stopped, recovery asks them nothing more.
func TestADenialOfAReusedStartRequestHoldsAfterARestart(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.svc.SetStarter(&starts{})
	r := heldRun(t, f)
	id, err := f.svc.RequestStart(ctx, *r, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond)
	held := domain.SandboxNotStartedReasonPrefix + (&carry.HeldError{Reason: reason.LFS}).Error()
	if _, err = f.db.HoldRunForOwner(ctx, r.ID, domain.RunNeedsAttention, held, domain.ActivityNeedsYou, nil, nil, string(reason.LFS)); err != nil {
		t.Fatal(err)
	}
	retried, err := f.db.GetRun(ctx, r.ID)
	if err != nil || retried.StatusChangedAt == nil || !retried.StatusChangedAt.After(f.now) {
		t.Fatalf("the retried hold %+v, %v; want its status changed after the request", retried, err)
	}
	if again, rerr := f.svc.RequestStart(ctx, *retried, reason.LFS); rerr != nil || again != id {
		t.Fatalf("the retry raised %s, %v; want the waiting %s reused", again, rerr, id)
	}
	f.now = time.Now()
	if _, err = f.svc.Decide(ctx, r.ID, id, false, person(f.owner)); err != nil {
		t.Fatal(err)
	}
	if err = f.svc.RequestHeldStart(ctx, *retried); err != nil {
		t.Fatal(err)
	}
	if waiting, werr := f.svc.Waiting(ctx, r.ID); werr != nil || len(waiting) != 0 {
		t.Fatalf("waiting requests after recovery %+v, %v; want none", waiting, werr)
	}
}

// TestARequestToStartOverAnUntakenAllowanceStartsTheSession: asked to
// start a held session whose owner's allowance stands and no start took,
// the service raises nothing, returns that allowance and starts the session
// to take it.
func TestARequestToStartOverAnUntakenAllowanceStartsTheSession(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	r := heldRun(t, f)
	id, err := f.svc.RequestStart(ctx, *r, reason.LFS)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.db.DecideCarryRequest(ctx, id, string(carry.RequestAllowed), f.owner.ID, "dev-laptop", f.now); err != nil {
		t.Fatal(err)
	}
	st := &starts{}
	f.svc.SetStarter(st)
	again, err := f.svc.RequestStart(ctx, *r, reason.LFS)
	if err != nil || again != id {
		t.Fatalf("the request raised %s, %v; want the allowance %s", again, err, id)
	}
	if len(st.runs) != 1 || st.runs[0] != r.ID {
		t.Fatalf("starts %v, want the session started once", st.runs)
	}
	if waiting, werr := f.svc.Waiting(ctx, r.ID); werr != nil || len(waiting) != 0 {
		t.Fatalf("waiting requests %+v, %v; want none", waiting, werr)
	}
}
