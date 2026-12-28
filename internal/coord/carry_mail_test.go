package coord

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// fakeCarryMail refuses mail from a confined session to one that is not,
// and records each target it was asked about.
type fakeCarryMail struct {
	mu       sync.Mutex
	confined map[domain.RunID]bool
	asked    []domain.RunID
}

func (f *fakeCarryMail) RefuseMail(_ context.Context, run, to domain.RunID, method string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, to)
	if to == "" || !f.confined[run] || f.confined[to] {
		return "", nil
	}
	return method + ": a carried session messages only carried sessions; ask the person with cloudfield-internal ask", nil
}

func (f *fakeCarryMail) RefuseMemory(_ context.Context, run domain.RunID, method string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.confined[run] {
		return "", nil
	}
	return method + ": a carried session writes no team memory; ask the person with cloudfield-internal ask", nil
}

func (f *fakeCarryMail) Confined(_ context.Context, run domain.RunID) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.confined[run], nil
}

func TestCarriedMailGateWalk(t *testing.T) {
	carried := &fakeCarryMail{confined: map[domain.RunID]bool{}}
	h := newHarness(t, 3, withQuestions(func(domain.RunID) bool { return true }), func(c *Config) { c.CarryMail = carried })
	h.questionsOn(true)
	ctx := t.Context()
	h.start()
	plain, confined, peer := h.run(0), h.run(1), h.run(2)
	carried.confined[confined], carried.confined[peer] = true, true
	for _, r := range []domain.RunID{plain, confined, peer} {
		if _, err := h.svc.Provision(ctx, r, nil); err != nil {
			t.Fatal(err)
		}
	}
	asked, perr := h.svc.Ask(ctx, plain, protocol.CoordAskParams{ToRunID: string(confined), Body: "is the fix pushed?", IdempotencyKey: "ask-plain"})
	if perr != nil {
		t.Fatalf("ask from an uncarried session: %v", perr)
	}
	refusal := func(method string) string {
		return method + ": a carried session messages only carried sessions; ask the person with cloudfield-internal ask"
	}
	client := h.dial(t, confined)

	err := client.Call(protocol.MethodCoordSend, sendParams(plain, "done"), nil)
	wantRPCError(t, err, protocol.CodeDenied, refusal(protocol.MethodCoordSend))
	err = client.Call(protocol.MethodCoordAsk, protocol.CoordAskParams{ToRunID: string(plain), Body: "which branch?", IdempotencyKey: "ask-out"}, nil)
	wantRPCError(t, err, protocol.CodeDenied, refusal(protocol.MethodCoordAsk))
	err = client.Call(protocol.MethodCoordReply, protocol.CoordReplyParams{QuestionID: asked.QuestionID, Body: "yes", IdempotencyKey: "reply-out"}, nil)
	wantRPCError(t, err, protocol.CodeDenied, refusal(protocol.MethodCoordReply))

	if err := client.Call(protocol.MethodCoordSend, sendParams(peer, "done"), nil); err != nil {
		t.Fatalf("send to a confined session: %v", err)
	}
	if err := client.Call(protocol.MethodCoordAsk, askOwnerParams("ask-owner", "Merge #12 now?"), nil); err != nil {
		t.Fatalf("ask the person: %v", err)
	}
	if err := h.dial(t, plain).Call(protocol.MethodCoordSend, sendParams(confined, "status?"), nil); err != nil {
		t.Fatalf("send from an uncarried session: %v", err)
	}
	for method, params := range map[string]any{
		protocol.MethodMemoryAdd:        protocol.MemoryAddParams{Kind: "fact", Text: "the login form posts twice"},
		protocol.MethodKnowledgeWrite:   protocol.KnowledgeWriteParams{Type: "rule", Text: "the login form posts twice"},
		protocol.MethodKnowledgePropose: protocol.KnowledgeWriteParams{Type: "rule", Text: "the login form posts twice"},
	} {
		wantRPCError(t, client.Call(method, params, nil), protocol.CodeDenied, method+": a carried session writes no team memory; ask the person with cloudfield-internal ask")
	}
	carried.mu.Lock()
	defer carried.mu.Unlock()
	want := []domain.RunID{plain, plain, plain, peer, "", confined}
	if len(carried.asked) != len(want) {
		t.Fatalf("targets checked = %v, want %v", carried.asked, want)
	}
	for i := range want {
		if carried.asked[i] != want[i] {
			t.Fatalf("targets checked = %v, want %v", carried.asked, want)
		}
	}
}

// coord.status tells a session whose sandbox started confined that it is
// carried, which picks the carried text of cloudfield-internal skill git.
func TestConfinedStatusSelectsCarriedGitSkill(t *testing.T) {
	carried := &fakeCarryMail{confined: map[domain.RunID]bool{}}
	h := newHarness(t, 2, func(c *Config) { c.CarryMail = carried })
	h.start()
	plain, confined := h.run(0), h.run(1)
	carried.confined[confined] = true
	for _, r := range []domain.RunID{plain, confined} {
		if _, err := h.svc.Provision(t.Context(), r, nil); err != nil {
			t.Fatal(err)
		}
		var status protocol.CoordStatusResult
		if err := h.dial(t, r).Call(protocol.MethodCoordStatus, nil, &status); err != nil {
			t.Fatal(err)
		}
		if status.Carried != (r == confined) {
			t.Errorf("%s: carried = %v", r, status.Carried)
		}
	}
}

// A session's own tools reach only its run socket, which answers no carry
// request and lifts no merge floor: those are a person's, on the member
// socket.
func TestRunsCannotAnswerTheirCarryRequestsOrLiftThemselves(t *testing.T) {
	h := newHarness(t, 1, func(c *Config) { c.CarryMail = &fakeCarryMail{confined: map[domain.RunID]bool{}} })
	for _, method := range []string{protocol.MethodRunInputRespond, protocol.MethodCarryLift, protocol.MethodCarryLiftUndo} {
		params := json.RawMessage(`{"run_id":"` + string(h.run(0)) + `","request_id":"carry-1","option_id":"allow-once"}`)
		resp := h.svc.handleParsed(t.Context(), h.run(0), protocol.Request{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: method, Params: params}, protocol.Response{})
		if resp.Error == nil || resp.Error.Code != protocol.CodeMethodNotFound {
			t.Errorf("%s from a session = %+v, want method not found", method, resp.Error)
		}
	}
}
