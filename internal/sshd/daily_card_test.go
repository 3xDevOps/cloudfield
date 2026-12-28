package sshd

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// TestCardCallPassesOnlyARunningCardWithTheCallsMethodAndParams: an
// Assistant call of a method a handler keeps to a card runs only under a
// running card of its member with the call's method and params; a
// person's own call passes as before.
func TestCardCallPassesOnlyARunningCardWithTheCallsMethodAndParams(t *testing.T) {
	t.Parallel()
	e := newTestEnv(t, nil)
	ctx := context.Background()
	method := protocol.MethodRunRepublish
	params := json.RawMessage(`{"run_id":"` + string(e.run.ID) + `"}`)
	now := time.Now()
	for _, c := range []struct{ id, method, params, state string }{
		{"card-running", method, string(params), protocol.AssistantCardRunning},
		{"card-pending", method, string(params), protocol.AssistantCardPending},
		{"card-approved", method, string(params), protocol.AssistantCardApproved},
		{"card-succeeded", method, string(params), protocol.AssistantCardSucceeded},
		{"card-other-method", protocol.MethodRunKill, string(params), protocol.AssistantCardRunning},
		{"card-other-params", method, `{"run_id":"run-other"}`, protocol.AssistantCardRunning},
	} {
		if err := e.db.AddAssistantCard(ctx, &store.AssistantCard{ID: c.id, MemberID: e.member.ID, Method: c.method,
			Params: c.params, Card: "{}", Origin: "{}", State: c.state, CreatedAt: now, ExpiresAt: now.Add(time.Hour)}); err != nil {
			t.Fatal(err)
		}
	}
	assistant := context.WithValue(ctx, assistantCallKey{}, true)
	vouched := func(v grants.Voucher) context.Context { return grants.WithVoucher(assistant, v) }
	refused := map[string]context.Context{
		"no voucher":       assistant,
		"a turn only":      vouched(grants.Voucher{Turn: "entry-1"}),
		"an unknown card":  vouched(grants.Voucher{Card: "card-unknown"}),
		"a pending card":   vouched(grants.Voucher{Card: "card-pending"}),
		"an approved card": vouched(grants.Voucher{Card: "card-approved"}),
		"a finished card":  vouched(grants.Voucher{Card: "card-succeeded"}),
		"another method":   vouched(grants.Voucher{Card: "card-other-method"}),
		"other params":     vouched(grants.Voucher{Card: "card-other-params"}),
	}
	want := method + ": the Assistant runs this only from a card you approve in the Cloudfield app"
	for name, callCtx := range refused {
		if perr := e.srv.cardCall(callCtx, e.member.ID, method, params); perr == nil || perr.Code != protocol.CodeDenied || perr.Message != want {
			t.Errorf("a call under %s = %v, want %q", name, perr, want)
		}
	}
	if perr := e.srv.cardCall(vouched(grants.Voucher{Card: "card-running"}), e.member.ID, method, params); perr != nil {
		t.Errorf("a call under its running card = %v", perr)
	}
	if perr := e.srv.cardCall(vouched(grants.Voucher{Card: "card-running"}), "mem-other", method, params); perr == nil {
		t.Error("a call under another member's running card passed")
	}
	if perr := e.srv.cardCall(ctx, e.member.ID, method, params); perr != nil {
		t.Errorf("a person's own call = %v", perr)
	}
}
