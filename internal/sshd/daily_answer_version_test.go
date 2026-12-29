package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/collab"
	"github.com/cloudfield-ai/cloudfield/internal/coord"
	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// replaceOwnerQuestion has the session replace question id, which askOwner
// asked under key, with a pick, raising its version.
func replaceOwnerQuestion(t *testing.T, svc *coord.Service, run domain.RunID, id, key string, inPerson bool) {
	t.Helper()
	if _, perr := svc.Ask(context.Background(), run, protocol.CoordAskParams{To: protocol.CoordAskOwner, Body: "Merge #12 now? (" + key + ")",
		IdempotencyKey: key + "-2", Replaces: id, CoordQuestionChoice: protocol.CoordQuestionChoice{Default: "wait", Pick: "merge", Reason: "the review passed", InPerson: inPerson,
			Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}}}); perr != nil {
		t.Fatal(perr)
	}
}

// TestOnlyACardAnswersALaterQuestionVersion: with assistant-actions on,
// the Assistant's answer to a question past version 1 runs from a card a
// person approved for that version; a grant never passes it, and with the
// option off it stays refused.
func TestOnlyACardAnswersALaterQuestionVersion(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	assistant := e.srv.AssistantLocal(e.member.ID)
	passed := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	replaceOwnerQuestion(t, svc, e.run.ID, passed, "k1", false)
	pass := grants.WithPass(grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"}), grants.Passed{Origin: "person", NeedKey: "question:" + passed, GrantID: "grant-1", GrantVersion: 1})
	if perr := answerQuestionCtx(t, assistant, pass, protocol.QuestionAnswerParams{QuestionID: passed, OptionID: "merge", Version: 2}); perr == nil ||
		perr.Code != protocol.CodeDenied || !strings.Contains(perr.Message, "only a card you approve answers it") {
		t.Fatalf("grant-passed answer to version 2 = %v; want it refused", perr)
	}
	if q, err := e.db.QuestionByID(t.Context(), passed); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question = %+v, %v; want it open", q, err)
	}

	raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: passed, OptionID: "merge", Version: 2, IdempotencyKey: "assistant-answer-k"})
	if _, perr := assistant.Call(answerCardCtx(t, e, "card-v2", protocol.AssistantCardRunning, raw, "mail"), protocol.MethodQuestionAnswer, raw); perr != nil {
		t.Fatalf("answer to version 2 under its running card: %v", perr)
	}
	q, err := e.db.QuestionByID(t.Context(), passed)
	if err != nil || q.State != protocol.QuestionAnswered || q.AnswerVersion != 2 || q.AnsweredBy != e.member.ID || q.AnsweredThrough != "" {
		t.Fatalf("question = %+v, %v; want version 2 answered as the member's own", q, err)
	}

	off := newDailyEnv(t, false)
	offSvc := questionService(t, off)
	id := askOwner(t, offSvc, off.run.ID, "k2", protocol.CoordQuestionChoice{})
	replaceOwnerQuestion(t, offSvc, off.run.ID, id, "k2", false)
	if perr := answerQuestionCtx(t, off.srv.AssistantLocal(off.member.ID), grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"}),
		protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 2}); perr == nil || !strings.Contains(perr.Message, "has a later version") {
		t.Fatalf("answer to version 2 with the option off = %v; want it refused", perr)
	}
}

// TestDailyAnswerReplayOnlyForSameMemberKeyAndAnswer: replay_only returns
// the result the Assistant's answer had only for the same member, key,
// answer and version, writes nothing, and refuses any other call: the
// question's other answered state as already answered, an open question as
// having no such answer.
func TestDailyAnswerReplayOnlyForSameMemberKeyAndAnswer(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	assistant := e.srv.AssistantLocal(e.member.ID)
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"})
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	replay := func(ctx context.Context, caller *Local, p protocol.QuestionAnswerParams) (protocol.QuestionAnswerResult, *protocol.Error) {
		t.Helper()
		p.ReplayOnly = true
		raw, _ := json.Marshal(p)
		out, perr := caller.Call(ctx, protocol.MethodQuestionAnswer, raw)
		var res protocol.QuestionAnswerResult
		if perr == nil {
			_ = json.Unmarshal(out, &res)
		}
		return res, perr
	}
	first := protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 1, IdempotencyKey: "assistant-answer-k1", RunID: string(e.run.ID)}

	if _, perr := replay(turn, assistant, first); perr == nil || perr.Code != protocol.CodeNotFound {
		t.Fatalf("replay before any answer = %v; want not found", perr)
	}
	if q, err := e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question after a replay = %+v, %v; want it open", q, err)
	}

	raw, _ := json.Marshal(first)
	if _, perr := assistant.Call(answerCardCtx(t, e, "card-1", protocol.AssistantCardRunning, raw, "mail"), protocol.MethodQuestionAnswer, raw); perr != nil {
		t.Fatalf("first answer: %v", perr)
	}
	if res, perr := replay(turn, assistant, first); perr != nil || res.State != protocol.QuestionAnswered || res.Version != 1 {
		t.Fatalf("replay of the first answer = %+v, %v; want answered at version 1", res, perr)
	}
	for name, p := range map[string]protocol.QuestionAnswerParams{
		"another key":     {QuestionID: id, OptionID: "merge", Version: 1, IdempotencyKey: "assistant-answer-k2"},
		"another answer":  {QuestionID: id, OptionID: "wait", Version: 1, IdempotencyKey: "assistant-answer-k1"},
		"words":           {QuestionID: id, Text: "merge", Version: 1, IdempotencyKey: "assistant-answer-k1"},
		"another version": {QuestionID: id, OptionID: "merge", Version: 2, IdempotencyKey: "assistant-answer-k1"},
	} {
		p.RunID = string(e.run.ID)
		if _, perr := replay(turn, assistant, p); perr == nil || perr.Code != protocol.CodeConflict || !strings.Contains(perr.Message, "is already answered") {
			t.Fatalf("replay with %s = %v; want already answered", name, perr)
		}
	}
	for name, runID := range map[string]string{"another session": "run-other", "no session": ""} {
		p := first
		p.RunID = runID
		if res, perr := replay(turn, assistant, p); perr == nil || perr.Code != protocol.CodeInvalidParams {
			t.Fatalf("replay naming %s = %+v, %v; want it refused", name, res, perr)
		}
	}
	if _, perr := replay(t.Context(), e.srv.Local(e.member.ID), first); perr == nil || perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("replay by a person = %v; want it refused", perr)
	}
	_, bob := addMember(t, e, "Bob", domain.RoleCollaborator, false)
	if res, perr := replay(turn, e.srv.AssistantLocal(bob.ID), first); perr == nil || perr.Code != protocol.CodeConflict {
		t.Fatalf("replay by another member's Assistant = %+v, %v; want already answered", res, perr)
	}

	off := newDailyEnv(t, false)
	offSvc := questionService(t, off)
	offID := askOwner(t, offSvc, off.run.ID, "k3", protocol.CoordQuestionChoice{})
	if _, perr := replay(turn, off.srv.AssistantLocal(off.member.ID), protocol.QuestionAnswerParams{QuestionID: offID, OptionID: "merge", IdempotencyKey: "k"}); perr == nil ||
		perr.Code != protocol.CodeInvalidParams {
		t.Fatalf("replay with the option off = %v; want it refused", perr)
	}
	if q, err := off.db.QuestionByID(t.Context(), offID); err != nil || q.State != protocol.QuestionOpen {
		t.Fatalf("question after a refused replay = %+v, %v; want it open", q, err)
	}
}

// TestDailyAnswerVersionDoesNotOpenPersonOnly: with assistant-actions on,
// a question with pictures or a group, or marked in_person, stays a
// person's at every version, even under a card.
func TestDailyAnswerVersionDoesNotOpenPersonOnly(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	assistant := e.srv.AssistantLocal(e.member.ID)
	pictures := askPictures(t, e, svc, e.run, "k1", false)
	inPerson := askOwner(t, svc, e.run.ID, "k2", protocol.CoordQuestionChoice{InPerson: true, Default: "wait",
		Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}})
	replaceOwnerQuestion(t, svc, e.run.ID, inPerson, "k2", true)
	grouped := askOwner(t, svc, e.run.ID, "k3", protocol.CoordQuestionChoice{Default: "wait", Group: &protocol.QuestionGroup{ID: "release"},
		Options: []protocol.CoordQuestionOption{{ID: "wait", Label: "Wait for the review"}, {ID: "merge", Label: "Merge now"}}})
	for name, id := range map[string]string{"pictures": pictures, "in person": inPerson, "group": grouped} {
		q, err := e.db.QuestionByID(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: q.Version})
		_, perr := assistant.Call(answerCardCtx(t, e, "card-"+id, protocol.AssistantCardRunning, raw, "mail"), protocol.MethodQuestionAnswer, raw)
		if perr == nil || perr.Code != protocol.CodeDenied {
			t.Fatalf("%s question at version %d under a card = %v; want it refused", name, q.Version, perr)
		}
		if q, err = e.db.QuestionByID(t.Context(), id); err != nil || q.State != protocol.QuestionOpen {
			t.Fatalf("%s question = %+v, %v; want it open", name, q, err)
		}
	}
}

// TestDailyAnswerReplayKeepsADeliveryItsReceipt: a replay of an answer
// to a needs-input question reports the stored state of the prompt that
// carried it: delivered only when it was sent with nothing outstanding,
// pending while it waits in the room or for the agent, and refused once it
// failed, was denied or cancelled, or is uncertain or not recorded.
func TestDailyAnswerReplayKeepsADeliveryItsReceipt(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	questionService(t, e)
	rooms := &handlerRoomService{postResult: collab.Result{Receipt: collab.ReceiptSent, Message: &store.RoomMessage{
		ID: "rm-fake", WorkspaceID: e.ws.ID, RunID: e.run.ID, Kind: store.RoomMessageSteerRequest, Body: "eu-west"}}}
	e.srv.cfg.Services.Rooms = rooms
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"})
	replay := func(id string) (protocol.QuestionAnswerResult, *protocol.Error) {
		raw, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: id, Text: "eu-west", IdempotencyKey: "a-" + id, RunID: string(e.run.ID), ReplayOnly: true})
		out, perr := e.srv.AssistantLocal(e.member.ID).Call(turn, protocol.MethodQuestionAnswer, raw)
		var res protocol.QuestionAnswerResult
		if perr == nil {
			_ = json.Unmarshal(out, &res)
		}
		return res, perr
	}
	now := time.Now()
	failure := &store.RoomMessageFailure{Code: "write_uncertain", Message: "the terminal write failed part-way"}
	// answered has the member answer a new needs-input question and, unless
	// put is nil, records the prompt that carried it, which put then moves.
	answered := func(key string, put func(id string) error) (question, message string) {
		t.Helper()
		needs := &store.Question{RunID: e.run.ID, Source: store.QuestionFromNeedsInput, IdempotencyKey: "needs-input:" + key,
			Text: "Which region?", Urgency: protocol.QuestionUrgencyBlocking}
		if _, err := e.db.CreateQuestion(t.Context(), needs, 0); err != nil {
			t.Fatal(err)
		}
		if _, perr := answerQuestion(t, e.srv.Local(e.member.ID), protocol.QuestionAnswerParams{QuestionID: needs.ID, Text: "eu-west", IdempotencyKey: "a-" + needs.ID}); perr != nil {
			t.Fatalf("answer: %v", perr)
		}
		if put == nil {
			return needs.ID, ""
		}
		q, err := e.db.QuestionByID(t.Context(), needs.ID)
		if err != nil {
			t.Fatal(err)
		}
		m := &store.RoomMessage{WorkspaceID: e.ws.ID, RunID: e.run.ID, ActorID: e.member.ID, Kind: store.RoomMessageSteerRequest, Body: "eu-west",
			IdempotencyKey: fmt.Sprintf("question:%s:%d", q.ID, q.ClosedAt.UnixNano())}
		if err := e.db.CreateRoomMessage(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if err := put(m.ID); err != nil {
			t.Fatal(err)
		}
		return needs.ID, m.ID
	}
	sent := func(id string) error {
		return e.db.TransitionRoomMessage(t.Context(), id, store.RoomMessageSent, &now, nil)
	}
	agentQueued := func(id string) error {
		if err := sent(id); err != nil {
			return err
		}
		_, err := e.db.MarkRoomMessageAgentQueued(t.Context(), id)
		return err
	}
	delivered := func(res protocol.QuestionAnswerResult, perr *protocol.Error) bool {
		return perr == nil && res.State == protocol.QuestionAnswered && res.Delivery == ""
	}
	pending := func(res protocol.QuestionAnswerResult, perr *protocol.Error) bool {
		return perr == nil && res.State == protocol.QuestionAnswered && res.Delivery == protocol.AnswerDeliveryQueued
	}
	refused := func(perr *protocol.Error, words string) bool {
		return perr != nil && perr.Code == protocol.CodeUnavailable && strings.Contains(perr.Message, words)
	}

	q, _ := answered("sent", sent)
	if res, perr := replay(q); !delivered(res, perr) {
		t.Fatalf("replay of a delivered answer = %+v, %v; want answered", res, perr)
	}
	q, m := answered("agent-queued", agentQueued)
	if res, perr := replay(q); !pending(res, perr) {
		t.Fatalf("replay of an answer queued for the agent = %+v, %v; want it pending", res, perr)
	}
	if _, err := e.db.SettleRoomMessageAgentDelivery(t.Context(), m, nil); err != nil {
		t.Fatal(err)
	}
	if res, perr := replay(q); !delivered(res, perr) {
		t.Fatalf("replay once the agent took it = %+v, %v; want answered", res, perr)
	}
	q, m = answered("agent-refused", agentQueued)
	if _, err := e.db.SettleRoomMessageAgentDelivery(t.Context(), m, &store.RoomMessageFailure{Code: "agent_refused", Message: "the agent refused the prompt"}); err != nil {
		t.Fatal(err)
	}
	if res, perr := replay(q); !refused(perr, "the answer did not reach session") {
		t.Fatalf("replay after the agent refused it = %+v, %v; want it refused", res, perr)
	}
	q, _ = answered("moderated", func(string) error { return nil })
	if res, perr := replay(q); !pending(res, perr) {
		t.Fatalf("replay of an answer waiting in the room = %+v, %v; want it pending", res, perr)
	}
	for _, to := range []store.RoomMessageState{store.RoomMessageDenied, store.RoomMessageCancelled} {
		q, _ = answered(string(to), func(id string) error {
			_, err := e.db.DecideRoomMessage(t.Context(), id, store.RoomMessageQueued, to, string(e.member.ID), now)
			return err
		})
		if res, perr := replay(q); !refused(perr, "the answer did not reach session") {
			t.Fatalf("replay of an answer whose prompt was %s = %+v, %v; want it refused", to, res, perr)
		}
	}
	q, _ = answered("uncertain", func(id string) error {
		return e.db.TransitionRoomMessage(t.Context(), id, store.RoomMessageUncertain, &now, failure)
	})
	if res, perr := replay(q); !refused(perr, "may have reached session") || !strings.Contains(perr.Message, "write_uncertain: the terminal write failed part-way") {
		t.Fatalf("replay of an answer whose delivery is uncertain = %+v, %v; want it uncertain", res, perr)
	}
	q, _ = answered("unrecorded", nil)
	if res, perr := replay(q); !refused(perr, "no delivery of it is recorded") {
		t.Fatalf("replay of an answer with no recorded delivery = %+v, %v; want it uncertain", res, perr)
	}
}
