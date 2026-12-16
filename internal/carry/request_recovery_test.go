package carry_test

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/carrytest"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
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
