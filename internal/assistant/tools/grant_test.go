package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestEveryActionHasAGrantCapability: each method the assistant may call
// that changes state names the capability a grant needs for it, is never
// granted, or is ungranted, so the dispatch backstop sees it; no read is.
func TestEveryActionHasAGrantCapability(t *testing.T) {
	for _, table := range []map[string]string{tiers, accessTiers} {
		for method, tier := range table {
			if acts := grant.Acts(method); acts != (tier != tierRead) {
				t.Errorf("%s (%s): grant.Acts = %v; map it, list it as restricted or ungranted in internal/grant, or remove it there", method, tier, acts)
			}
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
	if cards != 0 || slices.Contains(caller.calls, protocol.MethodQuestionAnswer) {
		t.Fatalf("refused answers raised %d cards and called %v", cards, caller.calls)
	}
	s.Delegates = func(context.Context) (bool, error) { return true, nil }
	if _, perr := s.dispatch(t.Context(), answer); perr != nil || cards != 1 || !slices.Contains(caller.calls, protocol.MethodQuestionAnswer) {
		t.Fatalf("answer for a member who uses grants = %v after %d cards, calls %v; want it judged and run", perr, cards, caller.calls)
	}
}

// TestAssistantAnswersNameNoVersion: a question.answer naming a version,
// even 0, or answering a question with pictures, a group or a later
// version, is refused before any card, and so before any grant decides or
// records it, so the Assistant never approves such a question; a card
// written again for one is refused too.
func TestAssistantAnswersNameNoVersion(t *testing.T) {
	caller := &attentionCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Delegates: func(context.Context) (bool, error) { return true, nil },
		Confirm: func(context.Context, protocol.AssistantConfirmation) error {
			cards++
			return nil
		}}
	for _, params := range []string{`{"question_id":"q-1","option_id":"merge","version":2}`, `{"question_id":"q-1","text":"merge","version":1}`,
		`{"question_id":"q-1","option_id":"merge","version":0}`, `{"question_id":"q-1","option_id":"merge","Version":2}`,
		`{"question_id":"q-1","option_id":"merge","VERSION":2}`, `{"question_id":"q-1","option_id":"merge","vErSiOn":0}`} {
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(params)})
		if perr == nil || perr.Code != protocol.CodeInvalidParams || !strings.Contains(perr.Message, "the Assistant answers no question with pictures or a later version") {
			t.Fatalf("answer %s = %v, want it refused", params, perr)
		}
	}
	if cards != 0 || len(caller.calls) != 0 {
		t.Fatalf("refused answers raised %d cards and called %v", cards, caller.calls)
	}
	for _, params := range []string{`{"question_id":"q-pictures","option_id":"a"}`, `{"question_id":"q-pictures","text":"bars"}`,
		`{"question_id":"q-v2","option_id":"a"}`, `{"question_id":"q-group","text":"ship"}`} {
		req := protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(params)}
		_, perr := s.dispatch(t.Context(), req)
		if perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "has pictures, a group, a later version or the in-person mark, so the Assistant cannot answer it") {
			t.Fatalf("answer %s = %v, want it refused before a card", params, perr)
		}
		c := protocol.AssistantConfirmation{Method: req.Method, Params: req.Params}
		if perr = s.Resummarize(t.Context(), &c); perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("card of %s written again = %v, want it refused", params, perr)
		}
	}
	if cards != 0 || slices.Contains(caller.calls, protocol.MethodQuestionAnswer) {
		t.Fatalf("refused answers raised %d cards and called %v", cards, caller.calls)
	}
}

// TestAnInPersonQuestionIsLeftToAPerson: the Assistant's answer to a plain
// question marked in_person is refused naming the mark, for a member with
// grants or without, before any card and without suggesting a grant; a card
// written again for one is refused too.
func TestAnInPersonQuestionIsLeftToAPerson(t *testing.T) {
	caller := &attentionCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Confirm: func(context.Context, protocol.AssistantConfirmation) error {
		cards++
		return nil
	}}
	req := protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(`{"question_id":"q-person","option_id":"a"}`)}
	for _, engaged := range []bool{false, true} {
		s.Delegates = func(context.Context) (bool, error) { return engaged, nil }
		_, perr := s.dispatch(t.Context(), req)
		if perr == nil || perr.Code != protocol.CodeDenied || strings.Contains(perr.Message, "grant set") ||
			!strings.Contains(perr.Message, "question q-person has pictures, a group, a later version or the in-person mark, so the Assistant cannot answer it; "+
				"answer it yourself under Needs you or with `cloudfield answer`") {
			t.Fatalf("answer to an in-person question, grants %v = %v, want it left to a person", engaged, perr)
		}
		c := protocol.AssistantConfirmation{Method: req.Method, Params: req.Params}
		if perr = s.Resummarize(t.Context(), &c); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "the in-person mark") {
			t.Fatalf("card of an in-person answer written again, grants %v = %v, want it refused", engaged, perr)
		}
	}
	if cards != 0 || slices.Contains(caller.calls, protocol.MethodQuestionAnswer) {
		t.Fatalf("refused answers raised %d cards and called %v", cards, caller.calls)
	}
}

// TestATurnTheAssistantStartedRecordsAPickOnAnInPersonQuestion: in a
// turn the Assistant started on its own, an option for a question marked
// in_person goes to its door, which only records it as a pick; a question
// with pictures, a group or a later version is still refused before it,
// and no answer reaches the session.
func TestATurnTheAssistantStartedRecordsAPickOnAnInPersonQuestion(t *testing.T) {
	caller := &attentionCaller{}
	var doors []string
	recorded := &protocol.Error{Code: protocol.CodeDenied, Message: "Recorded as your pick for question q-person; the person answers it."}
	s := &Server{Caller: caller, Member: "m1", Wake: true, Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
		doors = append(doors, string(c.Params))
		return recorded
	}}
	req := protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(`{"question_id":"q-person","option_id":"a"}`)}
	if _, perr := s.dispatch(t.Context(), req); perr != recorded || len(doors) != 1 {
		t.Fatalf("an option for an in-person question from a wake turn = %v after %d door calls, want it recorded at the door", perr, len(doors))
	}
	for _, id := range []string{"q-pictures", "q-group", "q-v2"} {
		req := protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(`{"question_id":"` + id + `","option_id":"a"}`)}
		if _, perr := s.dispatch(t.Context(), req); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "so the Assistant cannot answer it") {
			t.Fatalf("answer to %s from a wake turn = %v, want it refused before the door", id, perr)
		}
	}
	if len(doors) != 1 || slices.Contains(caller.calls, protocol.MethodQuestionAnswer) {
		t.Fatalf("door calls %v and session calls %v, want only the in-person pick at the door and no answer", doors, caller.calls)
	}
}

// TestAPersonOnlyQuestionIsRefusedWithAssistantAccess: with the
// assistant-access option on, in a conversation that read outside text, an
// answer to a question with pictures, a group, a later version or the
// in-person mark is still refused before any card or call, with grants or
// without; a card written again for one is refused too.
func TestAPersonOnlyQuestionIsRefusedWithAssistantAccess(t *testing.T) {
	caller := &attentionCaller{}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Access: true, Marked: func(context.Context) bool { return true },
		Confirm: func(context.Context, protocol.AssistantConfirmation) error {
			cards++
			return nil
		}}
	for _, engaged := range []bool{false, true} {
		s.Delegates = func(context.Context) (bool, error) { return engaged, nil }
		for _, id := range []string{"q-pictures", "q-group", "q-v2", "q-person"} {
			req := protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(`{"question_id":"` + id + `","option_id":"a"}`)}
			if _, perr := s.dispatch(t.Context(), req); perr == nil || perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "so the Assistant cannot answer it") {
				t.Fatalf("answer to %s with assistant-access, grants %v = %v, want it refused", id, engaged, perr)
			}
			c := protocol.AssistantConfirmation{Method: req.Method, Params: req.Params}
			if perr := s.Resummarize(t.Context(), &c); perr == nil || perr.Code != protocol.CodeDenied {
				t.Fatalf("card of an answer to %s written again with assistant-access, grants %v = %v, want it refused", id, engaged, perr)
			}
		}
	}
	if cards != 0 || slices.Contains(caller.calls, protocol.MethodQuestionAnswer) {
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

// TestAPickCarriesItsReasonOffTheCall: in a turn the Assistant started on
// its own, a reason on question.answer or run.input.respond is taken off
// the call and given to its door as the pick's reason; in a person's own
// turn it stays in the call's params, as before.
func TestAPickCarriesItsReasonOffTheCall(t *testing.T) {
	for _, tc := range []struct {
		method, params, want string
	}{
		{protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"merge","reason":"the tests pass"}`, `{"option_id":"merge","question_id":"q-1"}`},
		{protocol.MethodRunInputRespond, `{"run_id":"run-1","request_id":"req-1","option_id":"once","reason":"the tests pass"}`,
			`{"option_id":"once","request_id":"req-1","run_id":"run-1"}`},
	} {
		for _, wake := range []bool{true, false} {
			caller := &attentionCaller{}
			var got []protocol.AssistantConfirmation
			s := &Server{Caller: caller, Member: "m1", Wake: wake, Delegates: func(context.Context) (bool, error) { return true, nil },
				Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
					got = append(got, c)
					return &protocol.Error{Code: protocol.CodeDenied, Message: "recorded"}
				}}
			_, _ = s.dispatch(t.Context(), protocol.Request{Method: tc.method, Params: json.RawMessage(tc.params)})
			if len(got) != 1 {
				t.Fatalf("%s, wake %v: %d door calls, want one", tc.method, wake, len(got))
			}
			wantReason, wantParams := "the tests pass", tc.want
			if !wake {
				wantReason, wantParams = "", tc.params
			}
			var params any
			_ = json.Unmarshal(got[0].Params, &params)
			canon, _ := json.Marshal(params)
			var want any
			_ = json.Unmarshal([]byte(wantParams), &want)
			wantCanon, _ := json.Marshal(want)
			if got[0].Reason != wantReason || string(canon) != string(wantCanon) {
				t.Fatalf("%s, wake %v: door got reason %q, params %s; want %q, %s", tc.method, wake, got[0].Reason, canon, wantReason, wantCanon)
			}
		}
	}
}

// TestAnAnswerNamesAnOptionOrWordsNotBoth: every tool socket refuses a
// question.answer with both option_id and text before any card or door,
// with the server's own message.
func TestAnAnswerNamesAnOptionOrWordsNotBoth(t *testing.T) {
	for _, tc := range []struct {
		method, params, refusal string
	}{
		{protocol.MethodQuestionAnswer, `{"question_id":"q-1","option_id":"merge","text":"long names read better"}`, "one of option_id and text is required"},
		{protocol.MethodRunInputRespond, `{"run_id":"r-1","request_id":"p-1","option_id":"allow","text":"why"}`,
			"run.input.respond: a request is answered by option_id alone; it takes no text"},
	} {
		for _, wake := range []bool{true, false} {
			caller := &attentionCaller{}
			var doors int
			s := &Server{Caller: caller, Member: "m1", Wake: wake, Delegates: func(context.Context) (bool, error) { return true, nil },
				Confirm: func(context.Context, protocol.AssistantConfirmation) error {
					doors++
					return nil
				}}
			_, perr := s.dispatch(t.Context(), protocol.Request{Method: tc.method, Params: json.RawMessage(tc.params)})
			if perr == nil || perr.Code != protocol.CodeInvalidParams || perr.Message != tc.refusal {
				t.Fatalf("%s with an option and words, wake %v = %v; want %q", tc.method, wake, perr, tc.refusal)
			}
			if doors != 0 || slices.Contains(caller.calls, tc.method) {
				t.Fatalf("%s, wake %v: %d door calls and session calls %v; want none", tc.method, wake, doors, caller.calls)
			}
		}
	}
}
