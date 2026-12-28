package push

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/events"
)

// TestAMemberWithNoHoldIsPushedAsEverAcrossRestarts: for a member
// whose Assistant holds none of their pushes, on a server with no holds
// and on one whose holds hold nothing for them, with nothing carried,
// each need is pushed at once and in the order it came: a request that
// stands across a restart is pushed again, a status that stood before it
// is not, and the need after it is.
func TestAMemberWithNoHoldIsPushedAsEverAcrossRestarts(t *testing.T) {
	t.Parallel()
	for name, holds := range map[string]Holds{"no holds": nil, "holds that hold nothing": newFakeHolds()} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHarness(t)
			if holds != nil {
				h.withHolds(holds)
			}
			phone := h.subscribe(h.ada)
			run := h.run(h.ada, "Upgrade the linter", domain.LaunchACP)
			permission := notification{Title: "Upgrade the linter", Body: "Permission requested", Run: string(run.ID)}
			inputs := func(ids ...string) {
				t.Helper()
				var requests []domain.RunInputRequest
				for _, id := range ids {
					requests = append(requests, domain.RunInputRequest{ID: id, SessionID: "s1", Kind: "permission"})
				}
				h.runs.set(run.ID, requests...)
				h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
			}
			restart := func() {
				t.Helper()
				h.restart()
				h.publish(run, events.RunInputPayload{PendingInputs: h.runs.PendingInputs(run.ID)})
			}

			inputs("p1")
			phone.expect(t, permission)
			restart()
			phone.expect(t, permission)
			phone.expectNone(t, testQuiet)

			inputs("p1", "p2")
			phone.expectNone(t, testQuiet)
			inputs("p2")
			phone.expect(t, permission)
			phone.expectNone(t, testQuiet)

			inputs()
			phone.expect(t, notification{Title: "Upgrade the linter", Body: "No longer needs you", Run: string(run.ID), Clear: true})
			h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "needs input: which region?")
			phone.expect(t, notification{Title: "Upgrade the linter", Body: "which region?", Run: string(run.ID)})
			restart()
			h.publish(run, events.RunStatusPayload{To: domain.RunNeedsAttention, Activity: domain.ActivityNeedsYou, Reason: "needs input: which region?"})
			phone.expectNone(t, testQuiet)

			h.status(run, domain.RunNeedsAttention, domain.ActivityNeedsYou, "blocked: need the staging API key")
			phone.expect(t, notification{Title: "Upgrade the linter", Body: "Blocked: need the staging API key", Run: string(run.ID)})
			phone.expectNone(t, testQuiet)
		})
	}
}
