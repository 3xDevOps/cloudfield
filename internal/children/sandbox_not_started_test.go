package children

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A subsession whose sandbox did not start is not started again unattended:
// its parent is told once, with who can resume it, and stops waiting on it.
func TestParentIsToldOnceWhenASubsessionsSandboxDidNotStart(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "review", Task: "c"})
	h.settle()
	h.mail.db = h.db
	reason := domain.SandboxNotStartedReasonPrefix + "fake runtime: no room to start"
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunNeedsAttention, reason, domain.ActivityWaiting, nil, nil); err != nil {
		t.Fatal(err)
	}
	if n, _, err := h.db.UnfinishedChildren(h.ctx, parent.ID, time.Time{}); err != nil || n != 0 {
		t.Fatalf("unfinished subsessions = %d, %v; want none: the subsession will not report", n, err)
	}
	h.now = h.now.Add(2 * time.Minute)
	h.settle()
	h.now = h.now.Add(2 * time.Hour)
	h.settle()
	h.settle()
	var told []string
	for _, m := range h.mail.sent {
		if m.from == domain.RunID(child.RunID) {
			told = append(told, m.body)
		}
	}
	if len(told) != 1 {
		t.Fatalf("notices = %q, want one", told)
	}
	for _, want := range []string{"review", "its sandbox did not start", "cloudfield resume " + child.RunID, "Its owner Ada, ", reason,
		"cloudfield-internal subsession cancel --run-id " + child.RunID} {
		if !strings.Contains(told[0], want) {
			t.Fatalf("notice %q lacks %q", told[0], want)
		}
	}
	if strings.Contains(told[0], "send --to") {
		t.Fatalf("notice %q tells the parent to send mail, which does not start the sandbox", told[0])
	}
}
