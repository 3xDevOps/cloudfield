package sshd

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant"
	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	"github.com/3xDevOps/cloudfield/internal/domain"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// noHost is an assistant host for a service that starts no session.
type noHost struct{ assistant.Host }

// lateAssistant is the assistant service made once the server it calls is.
type lateAssistant struct{ AssistantService }

// countedReads is the Assistant's caller, counting its Needs you reads. Past
// a few it refuses them, so a recheck that starts another ends.
type countedReads struct {
	tools.Caller
	mu    sync.Mutex
	reads int
}

func (c *countedReads) Call(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *protocol.Error) {
	if method == protocol.MethodAttentionList {
		c.mu.Lock()
		c.reads++
		n := c.reads
		c.mu.Unlock()
		if n > 3 {
			return nil, &protocol.Error{Code: protocol.CodeInternal, Message: "Needs you was read again under a recheck"}
		}
	}
	return c.Caller.Call(ctx, method, params)
}

func (c *countedReads) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// TestARecheckStartsNoOtherRecheck: with a dismiss card and an answer card
// waiting, one Needs you read returns at once, both cards still listed or
// joined to their question, and the dismiss card's facts are read once,
// through the Assistant's own Needs you read, which rechecks nothing.
func TestARecheckStartsNoOtherRecheck(t *testing.T) {
	t.Parallel()
	reads := &countedReads{}
	late := &lateAssistant{}
	e := newTestEnv(t, func(c *Config) {
		c.AssistantActions = true
		c.Services.Assistant = late
	})
	svc := assistant.New(assistant.Config{Dir: t.TempDir(), Store: e.db, Host: noHost{}, Access: true, Actions: true,
		Caller: func(domain.MemberID) tools.Caller { return reads }})
	t.Cleanup(func() { _ = svc.Close() })
	late.AssistantService = svc
	reads.Caller = e.srv.AssistantLocal(e.member.ID)
	id := askOwner(t, questionService(t, e), e.run.ID, "k1", protocol.CoordQuestionChoice{})
	res, perr := e.srv.attentionList(t.Context(), e.member.ID, json.RawMessage(`{}`))
	if perr != nil {
		t.Fatal(perr)
	}
	state := ""
	for _, it := range res.(protocol.AttentionListResult).Items {
		if it.Question != nil && it.Question.ID == id {
			state = it.Question.State
		}
	}
	if state == "" {
		t.Fatalf("question %s is not in Needs you", id)
	}
	now := time.Now().UTC()
	for _, c := range []struct {
		id, method string
		params     any
		facts      []protocol.DailyFact
	}{
		{"card-dismiss", protocol.MethodQuestionDismiss, protocol.QuestionDismissParams{QuestionID: id},
			[]protocol.DailyFact{{Name: "question_state", Label: "Question", Value: state}}},
		{"card-answer", protocol.MethodQuestionAnswer, protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge"}, nil},
	} {
		params, err := json.Marshal(c.params)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(protocol.AssistantConfirmation{ID: c.id, Method: c.method, Params: params,
			Daily: &protocol.DailyCard{Title: "Act on Fix login's question", Target: protocol.DailyTarget{Kind: protocol.DailyTargetQuestion, ID: id, Label: "Fix login"}, Facts: c.facts}})
		if err != nil {
			t.Fatal(err)
		}
		if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: c.id, MemberID: e.member.ID, Method: c.method, Params: string(params),
			Card: string(raw), Origin: "{}", State: protocol.AssistantCardPending, CreatedAt: now, ExpiresAt: now.Add(10 * time.Minute)}); err != nil {
			t.Fatal(err)
		}
	}
	before := reads.count()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, perr = e.srv.attentionList(ctx, e.member.ID, json.RawMessage(`{}`)); perr != nil {
		t.Fatalf("Needs you with the cards waiting = %v", perr)
	}
	if n := reads.count() - before; n != 1 {
		t.Fatalf("one Needs you read made %d of the Assistant's, want the dismiss card's one fact read", n)
	}
	for _, card := range []string{"card-dismiss", "card-answer"} {
		row, err := e.db.AssistantCard(t.Context(), e.member.ID, card)
		if err != nil || row.State != protocol.AssistantCardPending {
			t.Fatalf("%s after the read = %+v, %v; want it still waiting", card, row, err)
		}
	}
}
