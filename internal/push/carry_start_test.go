package push

import (
	"context"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/carry"
	"github.com/3xDevOps/cloudfield/internal/carry/reason"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
)

// carrySessions shows a carry request as the scheduler does: as the run's
// pending input, published.
type carrySessions struct{ h *harness }

func (c carrySessions) Run(ctx context.Context, run domain.RunID) (*domain.Run, error) {
	return c.h.db.GetRun(ctx, run)
}

func (c carrySessions) Name(context.Context, domain.MemberID) (string, error) { return "Ada", nil }

func (c carrySessions) ShowRequest(_ context.Context, run domain.RunID, id, title string, to domain.MemberID, _ time.Time) error {
	r, err := c.h.db.GetRun(c.h.ctx, run)
	if err != nil {
		return err
	}
	in := carryInput(id, title, to)
	c.h.runs.set(run, in)
	c.h.publish(r, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{in}})
	return nil
}

func (c carrySessions) HideRequest(context.Context, domain.RunID, string) error { return nil }

func (c carrySessions) Message(context.Context, domain.RunID, string, string) error { return nil }

func (c carrySessions) Note(context.Context, domain.RunID, domain.MemberID, string) error { return nil }

// heldStart raises a request to start run as an ordinary session, as a held
// start of it does, and returns the request's id and its title.
func (h *harness) heldStart(run *domain.Run) (string, string) {
	h.t.Helper()
	svc := carry.NewService(h.db, carry.NoMarks{}, nil)
	svc.SetSessions(carrySessions{h})
	id, err := svc.RequestStart(h.ctx, *run, reason.LFS)
	if err != nil {
		h.t.Fatal(err)
	}
	inputs := h.runs.PendingInputs(run.ID)
	if len(inputs) != 1 || inputs[0].ID != id {
		h.t.Fatalf("pending inputs %+v, want the request %s", inputs, id)
	}
	return id, inputs[0].Title
}

// restart closes h's service and starts the next on the same store, which
// reads run again.
func (h *harness) restart(run domain.RunID) {
	h.t.Helper()
	if err := h.svc.Close(); err != nil {
		h.t.Fatal(err)
	}
	h.start()
	h.svc.Recheck(run)
}

func TestUnconfinedStartPushesAtOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone, bobs := h.subscribe(h.ada), h.subscribe(h.bob)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	allow, deny := carry.Answers(carry.RequestStart)
	want := Answer{Run: string(run.ID), Request: id, Allow: allow, Deny: deny}
	select {
	case got := <-phone.received:
		if got.Title != "Fix the login form" || got.Body != title || got.Answer == nil || *got.Answer != want {
			t.Fatalf("push = %+v (answer %+v), want %q answered by %+v", got, got.Answer, title, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the request was not pushed")
	}
	expectQuiet(t, phone, bobs)
}

func TestUnconfinedStartPushesOnceMoreAfterThirtyMinutes(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Fix the login form", domain.LaunchACP)
	id, title := h.heldStart(run)
	pushed := func() {
		t.Helper()
		select {
		case got := <-phone.received:
			if got.Body != title || got.Answer == nil || got.Answer.Request != id {
				t.Fatalf("push = %+v, want the request %s", got, id)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the request was not pushed")
		}
	}
	pushes := func(want int) {
		t.Helper()
		r, err := h.db.GetCarryRequest(h.ctx, id)
		if err != nil || r.Pushes != want {
			t.Fatalf("request %+v, %v; want %d pushes recorded", r, err, want)
		}
	}
	pushed()
	phone.expectNone(t, testQuiet)
	pushes(1)

	h.clock.advance(startRepush - time.Minute)
	h.restart(run.ID)
	phone.expectNone(t, testQuiet)

	h.clock.advance(time.Minute)
	h.svc.Recheck(run.ID)
	pushed()
	phone.expectNone(t, testQuiet)
	pushes(2)

	h.restart(run.ID)
	h.clock.advance(startRepush)
	h.svc.Recheck(run.ID)
	phone.expectNone(t, testQuiet)
	pushes(2)
}
