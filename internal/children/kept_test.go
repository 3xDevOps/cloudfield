package children

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// A parent settles the kept checkout of its own attached subsession once
// that ended. Any other session's is refused with why: an open subsession's,
// one a handoff detached, one never started, and a session that is not its
// subsession.
func TestAParentSettlesOnlyItsEndedSubsessionsCheckout(t *testing.T) {
	for _, method := range []string{"child.discard"} {
		t.Run(method, func(t *testing.T) {
			h := newHarness(t)
			h.enable(h.ada.ID, protocol.ChildSettingsParams{Enabled: on()})
			parent, other := h.run(h.ada.ID, domain.LaunchACP, "parent"), h.run(h.ada.ID, domain.LaunchACP, "other")
			child := domain.RunID(h.mustStart(parent.ID, protocol.ChildStartParams{Harness: "codex", Task: "review"}).RunID)
			call := func(from domain.RunID) (any, error) {
				return h.svc.HandleAgent(h.ctx, from, method, json.RawMessage(`{"run_id":"`+string(child)+`"}`))
			}
			refused := func(from domain.RunID, want int, words string) {
				t.Helper()
				if _, err := call(from); code(err) != want || !strings.Contains(err.Error(), words) {
					t.Fatalf("%s from %s = %v, want %d with %q", method, from, err, want, words)
				}
				if len(h.runs.settledKept) != 0 {
					t.Fatalf("a refused %s reached the scheduler: %v", method, h.runs.settledKept)
				}
			}
			refused(parent.ID, protocol.CodeInvalidState, "never started")
			h.settle()
			refused(parent.ID, protocol.CodeInvalidState, "has not ended (running); end it first with aether-internal subsession cancel --run-id "+string(child))
			h.end(child, domain.RunCompleted, "")
			refused(other.ID, protocol.CodeNotFound, "is not a subsession of session "+string(other.ID))

			if _, err := call(parent.ID); err != nil {
				t.Fatal(err)
			}
			if want := []domain.RunID{parent.ID + " " + domain.RunID(strings.TrimPrefix(method, "child.")) + "s " + child}; !slices.Equal(h.runs.settledKept, want) {
				t.Fatalf("the scheduler was asked %v, want %v", h.runs.settledKept, want)
			}
			h.runs.settledKept = nil
			if err := h.db.TransferRun(h.ctx, child, h.bob.ID); err != nil {
				t.Fatal(err)
			}
			refused(parent.ID, protocol.CodeDenied, "is detached from session")
		})
	}
}

// A session that may start subsessions may settle what they leave.
func TestCapabilitiesNameTheKeptCheckoutActions(t *testing.T) {
	h := newHarness(t)
	parent := h.run(h.ada.ID, domain.LaunchACP, "parent")
	caps, err := h.svc.Capabilities(context.Background(), parent.ID)
	if err != nil || !slices.Contains(caps, "child.discard") {
		t.Fatalf("capabilities = %v, %v; want child.discard", caps, err)
	}
}
