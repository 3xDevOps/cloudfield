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

// TestAssistantAnswersNameNoVersion: a question.answer naming a version,
// which only a question with pictures or past version 1 needs, is refused
// before any card or call, so the Assistant never approves a picture
// question on a card it proposed.
func TestAssistantAnswersNameNoVersion(t *testing.T) {
	caller := &attentionCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Delegates: func(context.Context) (bool, error) { return true, nil },
		Confirm: func(context.Context, protocol.AssistantConfirmation) error {
			cards++
			return nil
		}}
	for _, params := range []string{`{"question_id":"q-1","option_id":"merge","version":2}`, `{"question_id":"q-1","text":"merge","version":1}`} {
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(params)})
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "the Assistant answers no question with pictures or a later version") {
			t.Fatalf("answer %s = %v, want it refused", params, perr)
		}
	}
	if cards != 0 || len(caller.calls) != 0 {
		t.Fatalf("refused answers raised %d cards and called %v", cards, caller.calls)
	}
}

// TestAWatchTheServerWouldRefuseIsRefusedBeforeACard: a relaying
// watch.create from the Assistant naming another source or a server key is
// refused before any card or call.
func TestAWatchTheServerWouldRefuseIsRefusedBeforeACard(t *testing.T) {
	caller := &attentionCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Confirm: func(context.Context, protocol.AssistantConfirmation) error {
		cards++
		return nil
	}}
	for _, params := range []string{
		`{"target":{"kind":"run","run_id":"run-1"},"relay_to":["run-2"],"source":"dashboard"}`,
		`{"target":{"kind":"run","run_id":"run-1"},"relay_to":["run-2"],"idempotency_key":"assistant:run-1"}`,
	} {
		req := protocol.Request{Method: protocol.MethodWatchCreate, Params: json.RawMessage(params)}
		if _, perr := s.dispatch(t.Context(), req); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Fatalf("%s = %v, want it refused as invalid", params, perr)
		}
	}
	if cards != 0 || len(caller.calls) != 0 {
		t.Fatalf("refused watches raised %d cards and called %v", cards, caller.calls)
	}
}
