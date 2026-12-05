package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// TestEveryActionHasAGrantCapability: each method the assistant may call
// that changes state names the capability a grant needs for it, is never
// granted, or is ungranted, so the dispatch backstop sees it; no read is.
func TestEveryActionHasAGrantCapability(t *testing.T) {
	for method, tier := range tiers {
		if acts := grant.Acts(method); acts != (tier != tierRead) {
			t.Errorf("%s (%s): grant.Acts = %v; map it, list it as restricted or ungranted in internal/grant, or remove it there", method, tier, acts)
		}
	}
}

// TestQuestionAnswerOnlyForAMemberWhoUsesGrants: until the liaison's release
// switches it on, the tool socket refuses question.answer, naming
// `cloudfield grant set`, to a member who uses no grants, before any card
// or call; for one who does, the approver judges it.
func TestQuestionAnswerOnlyForAMemberWhoUsesGrants(t *testing.T) {
	caller := &attentionCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Confirm: func(context.Context, protocol.AssistantConfirmation) error {
		cards++
		return nil
	}}
	answer := protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge"}`)}
	for _, engaged := range []func(context.Context) (bool, error){nil, func(context.Context) (bool, error) { return false, nil }} {
		s.Delegates = engaged
		if _, perr := s.dispatch(t.Context(), answer); perr == nil || perr.Code != protocol.CodeDenied ||
			(engaged != nil && !strings.Contains(perr.Message, "`cloudfield grant set --workspace <name> --allow answer.questions`")) {
			t.Fatalf("answer for a member who uses no grants = %v, want it refused naming cloudfield grant set", perr)
		}
	}
	if cards != 0 || len(caller.calls) != 0 {
		t.Fatalf("refused answers raised %d cards and called %v", cards, caller.calls)
	}
	s.Delegates = func(context.Context) (bool, error) { return true, nil }
	if _, perr := s.dispatch(t.Context(), answer); perr != nil || cards != 1 || !slices.Contains(caller.calls, protocol.MethodQuestionAnswer) {
		t.Fatalf("answer for a member who uses grants = %v after %d cards, calls %v; want it judged and run", perr, cards, caller.calls)
	}
}
