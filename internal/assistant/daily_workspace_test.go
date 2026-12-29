package assistant

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestApprovedAdminCardsRunOnce: a workspace or settings call of the
// Assistant runs nothing while its card waits, and once, under that card,
// when it is approved.
func TestApprovedAdminCardsRunOnce(t *testing.T) {
	for method, params := range map[string]string{
		protocol.MethodWorkspaceDelete:       `{"workspace_id":"ws-1"}`,
		protocol.MethodWorkspaceAccessRevoke: `{"workspace_id":"ws-1","member_id":"m2"}`,
		protocol.MethodGrantRevoke:           `{"workspace_id":"ws-1"}`,
	} {
		w := newSessionWorld(t)
		c, done := w.call(method, params)
		if got := w.server.calls(method); len(got) != 0 {
			t.Fatalf("%s ran %v before its card was approved", method, got)
		}
		if err := w.approve(c.ID); err != nil {
			t.Fatal(err)
		}
		if err := wait(t, done); err != nil {
			t.Fatalf("approved %s = %v", method, err)
		}
		if got := w.server.calls(method); len(got) != 1 || got[0].params != params || got[0].card != c.ID {
			t.Fatalf("approved %s ran %+v, want once with %s from card %s", method, got, params, c.ID)
		}
	}
}
