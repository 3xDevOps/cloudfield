package children

import (
	"strings"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

func TestAParentHearsThatItsChildReachedItsDiskLimit(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	h.runs.newCLI = map[domain.RunID]bool{parent.ID: true}
	child := h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Purpose: "build", Task: "b"})
	h.settle()
	reason := domain.DiskLimitReasonPrefix + "32.1 GB of 32.0 GB"
	if _, err := h.db.UpdateRunStatus(h.ctx, domain.RunID(child.RunID), domain.RunNeedsAttention, reason, domain.ActivityNeedsYou, nil, nil); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(2 * time.Minute)
	h.settle()
	var told []string
	for _, m := range h.mail.sent {
		if m.from == domain.RunID(child.RunID) && m.to == parent.ID {
			told = append(told, m.body)
		}
	}
	if len(told) != 1 {
		t.Fatalf("notices = %+v; want one to the parent", h.mail.sent)
	}
	for _, want := range []string{"build", "reached its disk limit", "until a person resumes it", reason, "cloudfield-internal subsession cancel --run-id " + child.RunID} {
		if !strings.Contains(told[0], want) {
			t.Fatalf("notice %q lacks %q", told[0], want)
		}
	}
	if strings.Contains(told[0], "send --to") {
		t.Fatalf("notice %q tells the parent to send a message, which starts nothing", told[0])
	}
}
