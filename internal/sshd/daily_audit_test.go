package sshd

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/3xDevOps/cloudfield/internal/assistant/tools"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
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
	methods := []string{protocol.MethodQuestionAnswer}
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
