package push

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// lateRow is the store, calling late once, after the first checkouts are
// recorded told and before that call returns, and unsubscribed as a device
// is found gone.
type lateRow struct {
	*store.DB
	late, unsubscribed func()
}

func (s *lateRow) DeletePushSubscription(ctx context.Context, member domain.MemberID, endpoint string) error {
	s.unsubscribed()
	return s.DB.DeletePushSubscription(ctx, member, endpoint)
}

func (s *lateRow) TellKeptCheckouts(ctx context.Context, kept []domain.PublishRefusal, at time.Time) error {
	err := s.DB.TellKeptCheckouts(ctx, kept, at)
	if late := s.late; late != nil {
		s.late = nil
		late()
	}
	return err
}

// A subsession's checkout kept between the record of a parent's push and
// its send changes what is sent, and does not stop it: one push goes out.
// So does one kept while the parent's own is on its way.
func TestACheckoutKeptMeanwhileDoesNotStopThePush(t *testing.T) {
	for _, own := range []bool{false, true} {
		h := newHarness(t)
		phone := h.subscribe(h.ada)
		parent := h.run(h.ada, "lead", domain.LaunchACP)
		first, second := h.child(parent, "first"), h.child(parent, "second")
		want := "Checkouts kept for 2 subsessions: Resume or Discard each"
		if own {
			if err := h.db.SetRunCheckout(h.ctx, parent.ID, "/data/checkouts/lead", "cloudfield/ship"); err != nil {
				t.Fatal(err)
			}
			want = "Checkouts kept for this session and 1 subsession: Resume or Discard each"
		}
		row := func(run *domain.Run) {
			if err := h.db.SetPublishRefusal(h.ctx, domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: h.ws.ID, Branch: "cloudfield/ship",
				Outcome: domain.PublishCheckoutKept, Failure: "a stash holds work", UpdatedAt: time.Now().UTC()}); err != nil {
				t.Error(err)
			}
		}
		if own {
			row(parent)
		} else {
			row(first)
		}
		if err := h.svc.Close(); err != nil {
			t.Fatal(err)
		}
		h.stored = &lateRow{DB: h.db, late: func() { row(second) }}
		h.start()
		h.status(parent, domain.RunInterrupted, "", "server restarted")
		phone.expect(t, notification{Title: "lead", Body: want, Run: string(parent.ID)})
		phone.expectNone(t, testQuiet)
	}
}

// A subsession's checkout kept while the parent's own push is at one device
// does not stop it at the next, nor at the sink: each hears once, also when
// the first device is no longer subscribed.
func TestACheckoutKeptMidwayLeavesNoDeviceOut(t *testing.T) {
	const own = "Checkout kept for branch cloudfield/ship: Resume the session to work in it, or Discard it"
	const both = "Checkouts kept for this session and 1 subsession: Resume or Discard each"
	for _, gone := range []bool{false, true} {
		h := newHarness(t)
		heard := &sink{heard: make(chan string, 64)}
		first, second := h.subscribe(h.ada), h.subscribe(h.ada)
		parent := h.run(h.ada, "lead", domain.LaunchACP)
		child := h.child(parent, "child")
		if err := h.db.SetRunCheckout(h.ctx, parent.ID, "/data/checkouts/lead", "cloudfield/ship"); err != nil {
			t.Fatal(err)
		}
		row := func(run *domain.Run) {
			if err := h.db.SetPublishRefusal(h.ctx, domain.PublishRefusal{Run: run.ID, Key: run.ID, Workspace: h.ws.ID, Branch: "cloudfield/ship",
				Outcome: domain.PublishCheckoutKept, Failure: "a stash holds work", UpdatedAt: time.Now().UTC()}); err != nil {
				t.Error(err)
			}
		}
		row(parent)
		if err := h.svc.Close(); err != nil {
			t.Fatal(err)
		}
		h.sink, h.stored = heard, &lateRow{DB: h.db, unsubscribed: func() { row(child) }}
		if gone {
			first.answer.Store(http.StatusGone)
		} else {
			first.slow.Store(true)
		}
		h.start()
		h.status(parent, domain.RunInterrupted, "", "server restarted")
		if !gone {
			first.expect(t, notification{Title: "lead", Body: own, Run: string(parent.ID)})
			row(child)
			close(first.release)
		}
		second.expect(t, notification{Title: "lead", Body: both, Run: string(parent.ID)})
		heard.expect(t, fmt.Sprintf("%s needs %q, answered by %q", parent.ID, both, ""))
		first.expectNone(t, testQuiet)
		second.expectNone(t, testQuiet)
		if a, b := first.tries.Load(), second.tries.Load(); a != 1 || b != 1 {
			t.Errorf("sent %d and %d messages, want one to each device", a, b)
		}
	}
}
