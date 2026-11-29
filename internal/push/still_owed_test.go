package push

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/events"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// stillOwedHarness is a harness with a short stillOwed and one session of
// Ada's, who has a phone.
func stillOwedHarness(t *testing.T, stillOwed time.Duration) (*harness, *device, *domain.Run) {
	t.Helper()
	h := newHarness(t)
	h.stillOwed = stillOwed
	h.svc.stillOwed = stillOwed
	h.level(h.ada, protocol.NotifyAll)
	return h, h.subscribe(h.ada), h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
}

func (h *harness) ask(run *domain.Run, requests ...domain.RunInputRequest) {
	h.t.Helper()
	h.runs.set(run.ID, requests...)
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
}

var (
	firstPush = notification{Title: "Upgrade the linter", Body: "Permission requested"}
	stillPush = notification{Title: "Upgrade the linter", Body: stillOwedLead + "Permission requested"}
)

func of(run *domain.Run, n notification) notification {
	n.Run = string(run.ID)
	return n
}

// A request still open after stillOwed is announced once more, by the
// service's own timer, and never again.
func TestARequestStillOpenIsAnnouncedOnceMore(t *testing.T) {
	t.Parallel()
	h, phone, run := stillOwedHarness(t, 600*time.Millisecond)
	p1 := domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"}
	h.ask(run, p1)
	phone.expect(t, of(run, firstPush))
	phone.expect(t, of(run, stillPush))
	// Events and more time bring no third announcement.
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expectNone(t, 3*h.svc.stillOwed)
	h.ask(run)
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedBody, Run: string(run.ID), Clear: true})
}

// A request answered before it comes due is announced once: its timer dies
// with it.
func TestARequestAnsweredInTimeIsAnnouncedOnce(t *testing.T) {
	t.Parallel()
	h, phone, run := stillOwedHarness(t, 800*time.Millisecond)
	h.ask(run, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	phone.expect(t, of(run, firstPush))
	h.ask(run)
	phone.expect(t, notification{Title: "Upgrade the linter", Body: clearedBody, Run: string(run.ID), Clear: true})
	phone.expectNone(t, 3*h.svc.stillOwed)
}

// Each request counts from its own opening: one that became the session's
// need when an older one was answered is not "still" owed the moment it is
// first announced.
func TestARequestIsRaisedFromItsOwnOpening(t *testing.T) {
	t.Parallel()
	h, phone, run := stillOwedHarness(t, 800*time.Millisecond)
	older := domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"}
	younger := domain.RunInputRequest{ID: "p2", SessionID: "s1", Kind: "permission"}
	h.ask(run, older)
	phone.expect(t, of(run, firstPush))
	phone.expect(t, of(run, stillPush))
	// A second request opens, then the older one is answered: the younger
	// is a new need, announced as one and raised after its own wait.
	h.runs.set(run.ID, older, younger)
	asked := time.Now()
	h.ask(run, younger)
	phone.expect(t, of(run, firstPush))
	if early := time.Since(asked); early >= h.svc.stillOwed {
		t.Skipf("the machine took %v to announce the request", early)
	}
	phone.expect(t, of(run, stillPush))
	if waited := time.Since(asked); waited < h.svc.stillOwed {
		t.Fatalf("raised %v after it opened, want no sooner than %v", waited, h.svc.stillOwed)
	}
}

// A server that starts after a request came due takes its second
// announcement as made: it is never repeated.
func TestARestartDoesNotRaiseARequestAgain(t *testing.T) {
	t.Parallel()
	h, phone, run := stillOwedHarness(t, 600*time.Millisecond)
	h.ask(run, domain.RunInputRequest{ID: "p1", SessionID: "s1", Kind: "permission"})
	phone.expect(t, of(run, firstPush))
	phone.expect(t, of(run, stillPush))
	if err := h.svc.Close(); err != nil {
		t.Fatal(err)
	}
	h.start()
	h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
	phone.expectNone(t, time.Second)
}

// A need that is not a request, such as a question the agent reported or a
// blocked report, is announced once however long it stands.
func TestANeedThatIsNoQuestionIsNotRaised(t *testing.T) {
	t.Parallel()
	h, phone, run := stillOwedHarness(t, 400*time.Millisecond)
	h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
	phone.expect(t, notification{Title: "Upgrade the linter", Body: "which region?", Run: string(run.ID)})
	phone.expectNone(t, 4*h.svc.stillOwed)
}

// A request whose id ends like the raised key is still its own request.
func TestARequestIdCannotPassForARaisedOne(t *testing.T) {
	t.Parallel()
	h, phone, run := stillOwedHarness(t, time.Hour)
	h.ask(run, domain.RunInputRequest{ID: "q|still", SessionID: "s1", Kind: "permission"})
	phone.expect(t, of(run, firstPush))
	h.svc.mu.Lock()
	h.svc.stillOwed = 0
	h.svc.mu.Unlock()
	h.ask(run, domain.RunInputRequest{ID: "q", SessionID: "s1", Kind: "permission"})
	phone.expect(t, of(run, stillPush))
}
