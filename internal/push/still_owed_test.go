package push

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A request still open after stillOwed is announced once more, by the
// service's own timer, and never again.
func TestARequestStillOpenIsAnnouncedOnceMore(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.svc.stillOwed = 600 * time.Millisecond
	h.level(h.ada, protocol.NotifyAll)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	id := string(run.ID)
	ask := func(request string) {
		t.Helper()
		h.runs.set(run.ID, domain.RunInputRequest{ID: request, SessionID: "s1", Kind: "permission"})
		h.status(run, domain.RunRunning, domain.ActivityNeedsYou, "agent resumed")
		h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	}
	answer := func() {
		t.Helper()
		h.runs.set(run.ID)
		h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
		h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{}})
	}
	first := notification{Title: "Upgrade the linter", Body: "Permission requested", Run: id}
	cleared := notification{Title: "Upgrade the linter", Body: clearedBody, Run: id, Clear: true}

	ask("p1")
	phone.expect(t, first)
	phone.expect(t, notification{Title: "Upgrade the linter", Body: stillOwedLead + "Permission requested", Run: id})
	// Events and more time bring no third announcement.
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expectNone(t, 3*h.svc.stillOwed)
	answer()
	phone.expect(t, cleared)
}

// A request answered before stillOwedAfter is announced once.
func TestARequestAnsweredInTimeIsAnnouncedOnce(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.level(h.ada, protocol.NotifyAll)
	phone := h.subscribe(h.ada)
	run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
	id := string(run.ID)
	h.runs.set(run.ID, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	h.status(run, domain.RunRunning, domain.ActivityNeedsYou, "agent resumed")
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "Permission requested", Run: id})
	phone.expectNone(t, time.Second)
	h.runs.set(run.ID)
	h.status(run, domain.RunRunning, domain.ActivityWorking, "agent resumed")
	h.publish(run, events.RunInputPayload{PendingInputs: []domain.RunInputRequest{}})
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedBody, Run: id, Clear: true})
}
