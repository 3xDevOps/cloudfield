package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func replacedQuestion(version int) protocol.AttentionQuestion {
	q := openQuestion()
	q.Version = version
	return q
}

func wantAnswerKey(version, answer string) string {
	sum := sha256.Sum256([]byte(answer))
	return "assistant-answer-q-1-v" + version + "-" + hex.EncodeToString(sum[:])[:16]
}

// TestDailyAnswerCardRefusesStaleVersion: with assistant-actions on, an
// answer naming a version the question no longer has, or none for a
// replaced question, is refused before any card with the current version.
func TestDailyAnswerCardRefusesStaleVersion(t *testing.T) {
	for _, version := range []int{0, 1, 2} {
		caller := &askCaller{question: replacedQuestion(3)}
		card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge", Version: version})
		want := "question.answer: question q-1 is at version 3 now; read it again and answer that version"
		if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want || card != nil || answered(caller) {
			t.Fatalf("answer to version %d = %v, card %+v; want %q", version, perr, card, want)
		}
	}
	caller := &askCaller{question: replacedQuestion(3)}
	if card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge", Version: 3}); perr != nil || card == nil {
		t.Fatalf("answer to the current version 3 = %v, card %+v; want a card", perr, card)
	}
}

// TestDailyAnswerCardPinsVersionAndKey: the card's call carries the
// version read and a key the server makes from the question, version and
// answer, whatever key the Assistant sent, and says how often the session
// replaced its question.
func TestDailyAnswerCardPinsVersionAndKey(t *testing.T) {
	caller := &askCaller{question: replacedQuestion(2)}
	card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge", Version: 2, IdempotencyKey: "mine"})
	if perr != nil || card == nil {
		t.Fatalf("answer = %v, card %+v", perr, card)
	}
	p, err := protocol.DecodeParams[protocol.QuestionAnswerParams](card.Params)
	if err != nil || p.Version != 2 || p.IdempotencyKey != wantAnswerKey("2", "option:merge") {
		t.Fatalf("card params = %s (%v)", card.Params, err)
	}
	if !slices.Contains(card.Daily.Lines, protocol.DailyLine{Label: "Version", Value: "2 (the session replaced its question once)"}) ||
		!slices.Contains(card.Daily.Facts, protocol.DailyFact{Name: "question_version", Label: "Version", Value: "2"}) {
		t.Fatalf("card = %+v", card.Daily)
	}

	caller = &askCaller{question: replacedQuestion(4)}
	card, perr = answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", Text: "wait", Version: 4})
	if perr != nil || !slices.Contains(card.Daily.Lines, protocol.DailyLine{Label: "Version", Value: "4 (the session replaced its question 3 times)"}) {
		t.Fatalf("answer to version 4 = %v, card %+v", perr, card)
	}
	if p, _ = protocol.DecodeParams[protocol.QuestionAnswerParams](card.Params); p.IdempotencyKey != wantAnswerKey("4", "text:wait") {
		t.Fatalf("words answer key = %q", p.IdempotencyKey)
	}

	caller = &askCaller{question: openQuestion()}
	card, perr = answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	if perr != nil || slices.ContainsFunc(card.Daily.Lines, func(l protocol.DailyLine) bool { return l.Label == "Version" }) {
		t.Fatalf("version 1 card = %v, %+v; want no version line", perr, card)
	}
	if p, _ = protocol.DecodeParams[protocol.QuestionAnswerParams](card.Params); p.Version != 1 || p.IdempotencyKey != wantAnswerKey("1", "option:merge") {
		t.Fatalf("version 1 card params = %s", card.Params)
	}
}

// TestDailyAnswerRetryReturnsFirstResultWithoutCard: before a card, the
// socket asks the server for the result its key already had; a recorded
// one returns with no card, and with none the card is raised. A call that
// asks only for that result never raises a card.
func TestDailyAnswerRetryReturnsFirstResultWithoutCard(t *testing.T) {
	first := json.RawMessage(`{"state":"answered","version":2}`)
	caller := &askCaller{question: replacedQuestion(2), replayed: first}
	var cards int
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Shown: &seenVersions{},
		Delegates: func(context.Context) (bool, error) { return false, nil },
		Confirm: func(context.Context, protocol.AssistantConfirmation) error {
			cards++
			return nil
		}}
	call := func(params string) (json.RawMessage, *protocol.Error) {
		return s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(params)})
	}
	readNeedsYou(t, s)
	got, perr := call(`{"question_id":"q-1","option_id":"merge","version":2,"idempotency_key":"mine"}`)
	if perr != nil || string(got) != string(first) || cards != 0 {
		t.Fatalf("retry = %s, %v, %d cards; want the first result and no card", got, perr, cards)
	}
	if len(caller.answers) != 1 || !caller.answers[0].ReplayOnly || caller.answers[0].Version != 2 || caller.answers[0].IdempotencyKey != wantAnswerKey("2", "option:merge") {
		t.Fatalf("replay call = %+v", caller.answers)
	}

	caller.replayed, caller.answers = nil, nil
	if _, perr = call(`{"question_id":"q-1","option_id":"merge","version":2}`); perr != nil || cards != 1 {
		t.Fatalf("first answer = %v, %d cards; want a card", perr, cards)
	}
	if len(caller.answers) != 2 || !caller.answers[0].ReplayOnly || caller.answers[1].ReplayOnly {
		t.Fatalf("calls = %+v; want a replay, then the answer", caller.answers)
	}

	caller.replayed = json.RawMessage(`{"state":"answered","version":2,"delivery":"queued"}`)
	if got, perr = call(`{"question_id":"q-1","option_id":"merge","version":2,"replay_only":true}`); perr != nil || !strings.Contains(string(got), `"delivery":"queued"`) {
		t.Fatalf("replay of an answer still queued = %s, %v; want its delivery kept", got, perr)
	}
	caller.replayed = nil

	caller.answers = nil
	_, perr = call(`{"question_id":"q-1","option_id":"merge","version":2,"replay_only":true}`)
	if perr == nil || perr.Code != protocol.CodeNotFound || cards != 1 || answered(caller) {
		t.Fatalf("replay with nothing recorded = %v, %d cards, calls %+v; want the server's refusal and no card", perr, cards, caller.answers)
	}
}

// TestDailyAnswerVersionSwitchOff: with assistant-actions off, the
// Assistant names no version, asks for no replay, and a replaced question
// stays a person's, for a member who uses grants.
func TestDailyAnswerVersionSwitchOff(t *testing.T) {
	caller := &askCaller{question: replacedQuestion(2)}
	for _, params := range []protocol.QuestionAnswerParams{
		{QuestionID: "q-1", OptionID: "merge", Version: 2},
		{QuestionID: "q-1", OptionID: "merge", ReplayOnly: true, IdempotencyKey: "k"},
		{QuestionID: "q-1", OptionID: "merge"},
	} {
		card, perr := answerCardAdmitted(t, false, true, allowReads, caller, params)
		if perr == nil || card != nil || len(caller.answers) != 0 {
			t.Fatalf("answer %+v with the option off = %v, card %+v, calls %+v; want it refused", params, perr, card, caller.answers)
		}
	}
	_, perr := answerCardAdmitted(t, false, true, allowReads, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge"})
	if !strings.Contains(perr.Message, "a later version") {
		t.Fatalf("replaced question with the option off = %v", perr)
	}
}

// TestDailyAnswerVersionKeepsPersonOnlyRefused: with assistant-actions on,
// a question with pictures, a group or the in-person mark is refused at
// every version before any card.
func TestDailyAnswerVersionKeepsPersonOnlyRefused(t *testing.T) {
	for name, edit := range map[string]func(*protocol.AttentionQuestion){
		"pictures": func(q *protocol.AttentionQuestion) {
			q.Options[0].Pictures = []protocol.QuestionPicture{{PacketID: "p-1"}}
		},
		"group":     func(q *protocol.AttentionQuestion) { q.Group = &protocol.QuestionGroup{ID: "g-1"} },
		"in person": func(q *protocol.AttentionQuestion) { q.InPerson = true },
	} {
		q := replacedQuestion(2)
		edit(&q)
		caller := &askCaller{question: q}
		card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge", Version: 2})
		if perr == nil || perr.Code != protocol.CodeDenied || card != nil || answered(caller) {
			t.Fatalf("%s question at version 2 = %v, card %+v; want it refused", name, perr, card)
		}
	}
}

// TestDailyAnswerCardRefusedAtRunWhenReplaced: an approved answer card
// whose question the session replaced since runs nothing, says the version
// the question is at now, and offers to ask again.
func TestDailyAnswerCardRefusedAtRunWhenReplaced(t *testing.T) {
	caller := &askCaller{question: replacedQuestion(2)}
	card, perr := answerCard(t, true, caller, protocol.QuestionAnswerParams{QuestionID: "q-1", OptionID: "merge", Version: 2})
	if perr != nil {
		t.Fatal(perr)
	}
	caller.question = replacedQuestion(3)
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true}
	approved := protocol.AssistantConfirmation{Method: card.Method, Params: card.Params}
	perr = s.Resummarize(t.Context(), &approved)
	want := "Nothing was run: the session replaced this question; it is at version 3 now."
	if perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want || !FactChanged(perr) {
		t.Fatalf("approved card after a replacement = %v; want %q as a changed fact", perr, want)
	}
}

func TestSessionDetailMarksOnlyItsOpenQuestionVersions(t *testing.T) {
	shown := seenVersions{}
	s := Server{Shown: shown}
	s.sawVersions(json.RawMessage(`{"shown_run_id":"run-a"}`), json.RawMessage(`{
		"items":[{"run_id":"run-a","kind":"ask","question":{"id":"required","version":2}}],
		"optional":[{"run_id":"run-a","kind":"ask","question":{"id":"optional","version":3}},
		            {"run_id":"run-b","kind":"ask","question":{"id":"other","version":3}}],
		"defaulted":[{"run_id":"run-a","kind":"ask","question":{"id":"past","version":2}}]}`))
	if !shown.Seen("required", 2) || !shown.Seen("optional", 3) || shown.Seen("other", 3) || shown.Seen("past", 2) {
		t.Fatalf("question versions available for an answer card after reading run-a: %v", shown)
	}
}

// TestDailyAnswerCardOnlyForAVersionTheAssistantRead: an answer to a
// replaced question gets a card only for a version a read of Needs you
// returned in the conversation, not one a refusal named, and the card
// shows the session's pick and reason of that version.
func TestDailyAnswerCardOnlyForAVersionTheAssistantRead(t *testing.T) {
	q := replacedQuestion(3)
	q.Pick, q.Reason = "merge", "the review passed"
	caller := &askCaller{question: q}
	var card *protocol.AssistantConfirmation
	s := &Server{Caller: caller, Member: "m1", Access: true, Actions: true, AdmitRead: allowReads, Shown: &seenVersions{},
		Delegates: func(context.Context) (bool, error) { return false, nil },
		Confirm: func(_ context.Context, c protocol.AssistantConfirmation) error {
			card = &c
			return nil
		}}
	answer := func() *protocol.Error {
		_, perr := s.dispatch(t.Context(), protocol.Request{Method: protocol.MethodQuestionAnswer, Params: json.RawMessage(`{"question_id":"q-1","option_id":"merge","version":3}`)})
		return perr
	}
	want := "question.answer: you have not read version 3 of question q-1; read it with cloudfield_get_session, then answer the version it shows"
	if perr := answer(); perr == nil || perr.Code != protocol.CodeConflict || perr.Message != want || card != nil || answered(caller) {
		t.Fatalf("answer to a version no read returned = %v, card %+v; want %q", perr, card, want)
	}
	readNeedsYou(t, s)
	if perr := answer(); perr != nil || card == nil {
		t.Fatalf("answer to the version read = %v, card %+v; want a card", perr, card)
	}
	for _, line := range []protocol.DailyLine{{Label: "Session's pick", Value: "merge · Merge now"}, {Label: "Session's reason", Value: "the review passed"}} {
		if !slices.Contains(card.Daily.Lines, line) {
			t.Fatalf("card lines = %+v; want %+v", card.Daily.Lines, line)
		}
	}
}
