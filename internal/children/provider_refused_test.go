package children

import (
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A subsession the model provider keeps refusing tells its parent once until
// its turns start again, however many more turns are refused.
func TestParentIsToldOnceThatASubsessionsProviderKeepsRefusing(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "review", Task: "c"})
	h.settle()
	h.mail.db = h.db
	status := func(to domain.RunStatus, reason string, activity domain.RunActivity) {
		t.Helper()
		if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), to, reason, activity, nil, nil); err != nil {
			t.Fatal(err)
		}
	}
	h.runs.refusedSince = h.now
	status(domain.RunNeedsAttention, "The model provider refused 3 turns in a row", domain.ActivityNeedsYou)
	if n, _, err := h.db.UnfinishedChildren(h.ctx, parent.ID, time.Time{}); err != nil || n != 0 {
		t.Fatalf("unfinished subsessions = %d, %v; want none: the subsession will not report", n, err)
	}
	h.now = h.now.Add(2 * time.Minute)
	h.settle()
	status(domain.RunRunning, "agent resumed", domain.ActivityWorking)
	status(domain.RunNeedsAttention, "The model provider refused 4 turns in a row", domain.ActivityNeedsYou)
	h.now = h.now.Add(2 * time.Hour)
	h.settle()
	var told []string
	for _, m := range h.mail.sent {
		if m.from == domain.RunID(child.RunID) {
			told = append(told, m.body)
		}
	}
	want := "Subsession " + child.RunID + " (review) cannot continue: the model provider refused its last 3 turns. Mail does not wake it. " +
		"Its owner can start a new conversation in it or change its model; or end it with cloudfield-internal subsession cancel --run-id " + child.RunID + "."
	if len(told) != 1 || told[0] != want {
		t.Fatalf("notices = %q, want one: %q", told, want)
	}
}
