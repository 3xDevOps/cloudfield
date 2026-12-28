package present

import (
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

func TestReplacedChipKeepsWordsOnlyWhenSaved(t *testing.T) {
	t.Parallel()
	r := store.PresentRequest{ID: "prs-1", WorkspaceID: "ws-shop", Kind: protocol.PresentRule, State: protocol.PresentParked,
		Reason: "You asked to be asked first.", PayloadHash: "hash-1"}
	saved := &protocol.ScreenRule{Words: "ask me about database migrations first", Sentence: "I ask you first.",
		Enforcement: protocol.MemberRuleEnforced, Level: "outside"}

	got := Replaced(r, protocol.PresentShown, "rul-1", saved)
	if got.RequestID != "prs-1" || got.Kind != protocol.ScreenRuleKind || got.State != protocol.PresentShown || got.WorkspaceID != "ws-shop" || got.RuleID != "rul-1" || !got.Replaces {
		t.Fatalf("saved = %+v", got)
	}
	if got.Rule == nil || got.Rule.Words != saved.Words || got.Rule.Sentence != saved.Sentence || got.Rule.Level != "" {
		t.Fatalf("saved rule = %+v", got.Rule)
	}
	if saved.Level != "outside" {
		t.Fatal("Replaced changed the rule it was given")
	}
	for _, state := range []string{protocol.PresentWithdrawn, protocol.PresentClosed, protocol.PresentDismissed} {
		got := Replaced(r, state, "rul-1", saved)
		if got.RequestID != "prs-1" || got.State != state || got.Rule != nil || got.Reason != "" || !got.Replaces {
			t.Fatalf("%s = %+v", state, got)
		}
		if state == protocol.PresentClosed && got.RuleID != "" {
			t.Fatalf("a forgotten chip names its rule: %+v", got)
		}
	}
}
