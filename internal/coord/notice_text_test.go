package coord

import (
	"context"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// A server-written notice keeps the spacing within its lines, so a command
// it quotes for a path holding two spaces runs as printed.
func TestANoticeKeepsTheSpacingOfACommandItQuotes(t *testing.T) {
	h := newHarness(t, 1)
	run := h.run(0)
	body := "To raise it, an operator runs on the server:\nsudo git -C '/srv/Cloudfield  Data/repos/ws1.git' config receive.maxInputSize <bytes>"
	if _, err := h.svc.NotifyRun(context.Background(), run, run, "", body, "", "notice-spacing"); err != nil {
		t.Fatal(err)
	}
	page, err := h.db.ListRunMessages(context.Background(), store.RunMessageFilter{WorkspaceID: h.runs[0].WorkspaceID, RunID: run, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Items) != 1 || page.Items[0].Body != body {
		t.Fatalf("the inbox holds %d messages; want the notice whole:\n%q", len(page.Items), body)
	}
}
