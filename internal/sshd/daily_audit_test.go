package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/assistant/tools"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// runningCard stores a card of e's member, running for method and params,
// with daily as its payload.
func runningCard(t *testing.T, e *testEnv, id, method string, params json.RawMessage, daily *protocol.DailyCard) {
	t.Helper()
	raw, err := json.Marshal(protocol.AssistantConfirmation{ID: id, Method: method, Params: params, Daily: daily})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if err = e.db.AddAssistantCard(t.Context(), &store.AssistantCard{ID: id, MemberID: e.member.ID, Method: method, Params: string(params),
		Card: string(raw), Origin: "{}", State: protocol.AssistantCardRunning, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
}

// auditRows are the audit entries of method that came in via.
func auditRows(t *testing.T, e *testEnv, method, via string) []*store.AuditEntry {
	t.Helper()
	rows, err := e.db.ListAudit(t.Context(), store.AuditQuery{Method: method, Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	return slices.DeleteFunc(rows, func(r *store.AuditEntry) bool { return r.Via != via })
}

// dailyMethodsAudited are the daily methods, and the shared methods a
// daily card runs.
func dailyMethodsAudited(t *testing.T) []string {
	t.Helper()
	// These shared methods use daily cards without any mutable facts to recheck.
	methods := []string{protocol.MethodQuestionAnswer, protocol.MethodRunLaunch}
	for method := range methodHandlers {
		if tools.Rechecks(protocol.AssistantConfirmation{Method: method, Daily: &protocol.DailyCard{}}) {
			methods = append(methods, method)
		}
	}
	slices.Sort(methods)
	if len(methods) < 10 {
		t.Fatalf("daily methods = %v, want every one the tool socket keeps behind assistant-actions", methods)
	}
	return methods
}

// TestDashboardListsEveryDailyMethod: the dashboard's list of the methods
// a daily record can name, against which its tool map is tested, is the
// server's.
func TestDashboardListsEveryDailyMethod(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../web/src/lib/assistant-tools/daily-methods.json")
	if err != nil {
		t.Fatal(err)
	}
	var listed []string
	if err = json.Unmarshal(raw, &listed); err != nil {
		t.Fatal(err)
	}
	if want := dailyMethodsAudited(t); !slices.Equal(listed, want) {
		t.Fatalf("web/src/lib/assistant-tools/daily-methods.json = %v, want %v", listed, want)
	}
}

// TestEveryDailyCardCallIsAuditedWithItsCard: each daily method, and each
// shared method a daily card runs, called by the Assistant from the card a
// person approved for it, leaves an audit entry naming the card and the
// card approval.
func TestEveryDailyCardCallIsAuditedWithItsCard(t *testing.T) {
	t.Parallel()
	e := portableEnv(t, func(c *Config) { c.AssistantActions = true })
	if err := e.db.SetWorkspaceKnowledge(t.Context(), e.ws.ID, true); err != nil {
		t.Fatal(err)
	}
	daily := &protocol.DailyCard{Title: "Act on Fix login", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: string(e.run.ID), Label: "Fix login"}}
	params := json.RawMessage(fmt.Sprintf(`{"run_id":%q}`, e.run.ID))
	succeeds := map[string]json.RawMessage{
		protocol.MethodDailyKnowledgePropose: json.RawMessage(fmt.Sprintf(`{"workspace_id":%q,"type":"rule","text":"Run the tests."}`, e.ws.ID)),
	}
	for i, method := range dailyMethodsAudited(t) {
		id := fmt.Sprintf("card-%d", i)
		p, ok := succeeds[method]
		if !ok {
			p = params
		}
		runningCard(t, e, id, method, p, daily)
		ctx := grants.WithVoucher(context.Background(), grants.Voucher{Card: id})
		if _, perr := e.srv.AssistantLocal(e.member.ID).Call(ctx, method, p); ok && perr != nil {
			t.Errorf("%s from its card = %v", method, perr)
		}
		rows := auditRows(t, e, method, ViaAssistant)
		if len(rows) == 0 || rows[0].Approval != store.ApprovalCard || rows[0].CardID != id {
			t.Errorf("audit of %s from card %s = %+v, want approval card naming it", method, id, rows)
		}
	}
}

// TestDailyMethodCalledWithoutItsCardRecordsNoCard: a person's own call of
// a daily method names no card in its audit entry, even with a card for it
// running, and nor does the Assistant's call from a card with no daily
// payload, as every card is with assistant-actions off.
func TestDailyMethodCalledWithoutItsCardRecordsNoCard(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	daily := &protocol.DailyCard{Title: "Act on Fix login", Target: protocol.DailyTarget{Kind: protocol.DailyTargetRun, ID: string(e.run.ID), Label: "Fix login"}}
	params := json.RawMessage(fmt.Sprintf(`{"run_id":%q}`, e.run.ID))
	audited := 0
	for i, method := range dailyMethodsAudited(t) {
		id := fmt.Sprintf("card-%d", i)
		runningCard(t, e, id, method, params, daily)
		ctx := grants.WithVoucher(context.Background(), grants.Voucher{Card: id})
		_, _ = e.srv.Local(e.member.ID).Call(ctx, method, params)
		rows, err := e.db.ListAudit(t.Context(), store.AuditQuery{Method: method, Limit: 50})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range rows {
			audited++
			if r.Approval != "" || r.CardID != "" {
				t.Errorf("audit of a person's own %s = %+v, want no card", method, r)
			}
		}
	}
	if audited == 0 {
		t.Fatal("no person's call of a daily method was audited")
	}

	off := newDailyEnv(t, false)
	params = json.RawMessage(fmt.Sprintf(`{"run_id":%q}`, off.run.ID))
	runningCard(t, off, "card-plain", protocol.MethodRunKill, params, nil)
	ctx := grants.WithVoucher(context.Background(), grants.Voucher{Card: "card-plain"})
	_, _ = off.srv.AssistantLocal(off.member.ID).Call(ctx, protocol.MethodRunKill, params)
	rows := auditRows(t, off, protocol.MethodRunKill, ViaAssistant)
	if len(rows) != 1 || rows[0].Approval != "" || rows[0].CardID != "" {
		t.Fatalf("audit of the Assistant's call from a card with no daily payload = %+v, want one naming no card", rows)
	}
}

// TestAnswerReplayWritesNoAuditRow: the Assistant's answer leaves one
// question.answer audit entry, naming its card; a replay_only call before
// or after it adds none, and a person's and a connector's own answers are
// audited.
func TestAnswerReplayWritesNoAuditRow(t *testing.T) {
	t.Parallel()
	e := newDailyEnv(t, true)
	svc := questionService(t, e)
	assistant := e.srv.AssistantLocal(e.member.ID)
	turn := grants.WithVoucher(t.Context(), grants.Voucher{Turn: "entry-1"})
	id := askOwner(t, svc, e.run.ID, "k1", protocol.CoordQuestionChoice{})
	answer := protocol.QuestionAnswerParams{QuestionID: id, OptionID: "merge", Version: 1, IdempotencyKey: "assistant-answer-k1", RunID: string(e.run.ID)}
	replay := answer
	replay.ReplayOnly = true
	rawReplay, _ := json.Marshal(replay)
	raw, _ := json.Marshal(answer)

	if _, perr := assistant.Call(turn, protocol.MethodQuestionAnswer, rawReplay); perr == nil {
		t.Fatal("replay before the answer succeeded")
	}
	if _, perr := assistant.Call(answerCardCtx(t, e, "card-1", protocol.AssistantCardRunning, raw, "mail"), protocol.MethodQuestionAnswer, raw); perr != nil {
		t.Fatalf("answer: %v", perr)
	}
	if _, perr := assistant.Call(turn, protocol.MethodQuestionAnswer, rawReplay); perr != nil {
		t.Fatalf("replay after the answer: %v", perr)
	}
	rows := auditRows(t, e, protocol.MethodQuestionAnswer, ViaAssistant)
	if len(rows) != 1 || rows[0].Approval != store.ApprovalCard || rows[0].CardID != "card-1" {
		t.Fatalf("Assistant's question.answer audit = %+v, want one entry naming card-1", rows)
	}

	connector := e.srv.ConnectorLocal(ConnectorGrant{Member: e.member.ID}, "con-test", "ChatGPT",
		[]string{ConnectorScopeRead, ConnectorScopeWrite, ConnectorScopeControl})
	for via, caller := range map[string]*Local{ViaDashboard: e.srv.Local(e.member.ID), ViaConnector: connector} {
		q := askOwner(t, svc, e.run.ID, "k-"+via, protocol.CoordQuestionChoice{})
		p, _ := json.Marshal(protocol.QuestionAnswerParams{QuestionID: q, OptionID: "merge"})
		if _, perr := caller.Call(t.Context(), protocol.MethodQuestionAnswer, p); perr != nil {
			t.Fatalf("%s answer: %v", via, perr)
		}
		if rows := auditRows(t, e, protocol.MethodQuestionAnswer, via); len(rows) != 1 {
			t.Errorf("%s question.answer audit = %+v, want one entry", via, rows)
		}
	}
}
