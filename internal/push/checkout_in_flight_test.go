package push

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// lateRow is the store, calling late once, after the first checkouts are
// recorded told and before that call returns.
type lateRow struct {
	*store.DB
	late func()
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
		h.stored = &lateRow{h.db, func() { row(second) }}
		h.start()
		h.status(parent, domain.RunInterrupted, "", "server restarted")
		phone.expect(t, notification{Title: "lead", Body: want, Run: string(parent.ID)})
		phone.expectNone(t, testQuiet)
	}
}
