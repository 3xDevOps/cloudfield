package acphost

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	acp "github.com/coder/acp-go-sdk"
)

// An agent's permission request waits for a person until AutoAnswer says
// otherwise, and from then on is answered allow_once at once and recorded
// as answered automatically, with its text.
func TestAutoAnswerAllowsOnceWithoutAPerson(t *testing.T) {
	m := newMockAgent(t, loadFixture(t, "claude"))
	got := make(chan string, 1)
	var alwaysOnly, plan atomic.Bool
	m.onPrompt = func(m *mockAgent, call promptCall) (any, *acp.RequestError) {
		req := m.permissionRequest()
		if plan.Load() {
			req["toolCall"] = map[string]any{"toolCallId": "t2", "title": "Ready to code?", "kind": "switch_mode", "status": "pending"}
		}
		if alwaysOnly.Load() {
			req["options"] = []any{
				map[string]any{"optionId": "forever", "name": "Always", "kind": "allow_always"},
				map[string]any{"optionId": "reject", "name": "Reject", "kind": "reject_once"},
			}
		}
		res, err := m.request(call.ctx, acp.ClientMethodSessionRequestPermission, req)
		if err != nil {
			got <- err.Error()
		} else {
			got <- string(res)
		}
		return map[string]any{"stopReason": "end_turn"}, nil
	}
	var on atomic.Bool
	var asked atomic.Value
	s, rec := startMock(t, m, Config{AutoAnswer: func(r Request, _ <-chan struct{}) (AutoAnswer, bool) {
		asked.Store(r.Title)
		return AutoAnswer{By: "mem-ada", From: "session"}, on.Load()
	}})

	if _, err := s.Prompt(context.Background(), textPrompt("clean"), false, nil); err != nil {
		t.Fatal(err)
	}
	pending := rec.waitInputs(t, 1)
	if err := s.Answer(pending[0].ID, "allow", nil); err != nil {
		t.Fatal(err)
	}
	<-got
	rec.waitIdle(t)

	on.Store(true)
	if _, err := s.Prompt(context.Background(), textPrompt("clean again"), false, nil); err != nil {
		t.Fatal(err)
	}
	if res := <-got; res != `{"outcome":{"optionId":"allow","outcome":"selected"}}` {
		t.Fatalf("agent got %s", res)
	}
	rec.waitIdle(t)
	if asked.Load() != "rm -rf build" {
		t.Fatalf("AutoAnswer saw %q", asked.Load())
	}
	reqs := ofKind(items(t, s), KindRequest)
	last := reqs[len(reqs)-1].Request
	if len(reqs) != 3 || last.Status != RequestAnswered || last.Answer != "allow" || last.Title != "rm -rf build" ||
		last.Auto == nil || *last.Auto != (AutoAnswer{By: "mem-ada", From: "session"}) {
		t.Fatalf("request items %+v, last %+v", reqs, last)
	}
	if reqs[1].Request.Auto != nil {
		t.Fatalf("a person's answer is recorded as automatic: %+v", reqs[1].Request)
	}

	plan.Store(true)
	if _, err := s.Prompt(context.Background(), textPrompt("plan"), false, nil); err != nil {
		t.Fatal(err)
	}
	pending = rec.waitInputs(t, 1)
	if err := s.Answer(pending[0].ID, "reject", nil); err != nil {
		t.Fatal(err)
	}
	if res := <-got; res != `{"outcome":{"optionId":"reject","outcome":"selected"}}` {
		t.Fatalf("a plan approval was not left to a person: %s", res)
	}
	rec.waitIdle(t)
	plan.Store(false)

	alwaysOnly.Store(true)
	if _, err := s.Prompt(context.Background(), textPrompt("and again"), false, nil); err != nil {
		t.Fatal(err)
	}
	pending = rec.waitInputs(t, 1)
	if err := s.Answer(pending[0].ID, "reject", nil); err != nil {
		t.Fatal(err)
	}
	if res := <-got; res != `{"outcome":{"optionId":"reject","outcome":"selected"}}` {
		t.Fatalf("a request with no allow_once option was not left to a person: %s", res)
	}
}

// After a restart reattaches a session, its keeper sends again whatever the
// last server process left unanswered, including a request a person
// rejected as that process ended. The log has each of those, and none is
// answered automatically; a request the log never held is new.
func TestAutoAnswerLeavesLoggedRequestsToAPerson(t *testing.T) {
	log, err := OpenLog(filepath.Join(t.TempDir(), "run.items.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	// An earlier turn: a request answered automatically, and one a person
	// rejected, whose reply may not have reached the keeper.
	for _, it := range []Item{
		{Kind: KindRequest, Request: &Request{ID: "old", Kind: RequestPermission, RPCID: "9", Status: RequestAnswered, Answer: "allow", Auto: &AutoAnswer{By: "mem-ada"}}},
		{Kind: KindRequest, Request: &Request{ID: "no", Kind: RequestPermission, RPCID: "5", Status: RequestPending}},
		{Kind: KindRequest, Request: &Request{ID: "no", Kind: RequestPermission, RPCID: "5", Status: RequestAnswered, Answer: "reject"}},
		{Kind: KindTurnStart},
	} {
		if err := log.Append(&it); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range []Request{
		{ID: "a", Kind: RequestPermission, RPCID: "7", Status: RequestPending},
		{ID: "b", Kind: RequestPermission, RPCID: "8", Status: RequestPending},
		{ID: "b", Kind: RequestPermission, RPCID: "8", Status: RequestAnswered, Answer: "reject"},
	} {
		if err := log.Append(&Item{Kind: KindRequest, Request: &r}); err != nil {
			t.Fatal(err)
		}
	}
	c := &Conn{}
	if c.fromBeforeRestart("7") {
		t.Fatal("a request on a connection that was never adopted counts as sent before a restart")
	}
	c.loggedRequests(LoggedRequestRPCs(log))
	for rpc, want := range map[string]bool{"7": true, "8": true, "5": true, "9": false} {
		if got := c.fromBeforeRestart(rpc); got != want {
			t.Errorf("request %s from before the restart = %v, want %v", rpc, got, want)
		}
	}
	c.loggedRequests(nil, false)
	if !c.fromBeforeRestart("9") {
		t.Fatal("with an unreadable log, a request was taken for new")
	}
}

func TestAutoAllowOnlyOneUnambiguousToolChoice(t *testing.T) {
	option := func(id, kind string) map[string]string {
		return map[string]string{"optionId": id, "kind": kind, "name": id}
	}
	allow, reject := option("yes", "allow_once"), option("no", "reject_once")
	always := option("always", "allow_always")
	usual := []any{always, allow, reject}
	const (
		allowed   = `{"outcome":{"optionId":"yes","outcome":"selected"}}`
		rejected  = `{"outcome":{"optionId":"no","outcome":"selected"}}`
		cancelled = `{"outcome":{"outcome":"cancelled"}}`
	)
	for _, tc := range []struct {
		name, kind, id, method string
		options                []any
		want                   string
	}{
		{"tool", "execute", "t", "", usual, allowed},
		{"ordinary other", "other", "t", "", usual, allowed},
		{"EnterPlanMode", "other", "toolu_1", "", []any{allow, reject}, rejected},
		{"plan", "switch_mode", "t", "", usual, rejected},
		{"missing kind", "", "t", "", usual, rejected},
		{"unknown kind", "unknown", "t", "", usual, rejected},
		{"missing tool id", "edit", "", "", usual, rejected},
		{"extension id", "other", "pi-ui-2", "", usual, rejected},
		{"Pi confirm", "other", "pi-ui-3", "confirm", usual, rejected},
		{"MCP confirm", "other", "t", "confirm", usual, allowed},
		{"MCP select", "other", "t", "select", usual, allowed},
		{"Pi choices", "other", "pi-ui-1", "select", []any{allow, option("second", "allow_once")}, cancelled},
		{"two allows", "edit", "t", "", []any{allow, option("second", "allow_once"), reject}, rejected},
		{"empty id", "edit", "t", "", []any{option("", "allow_once"), reject}, rejected},
		{"shared id", "edit", "t", "", []any{allow, option("yes", "allow_always"), reject}, rejected},
		{"shared reject id", "edit", "t", "", []any{option("no", "allow_once"), reject}, cancelled},
		{"two rejects", "edit", "t", "", []any{reject, option("second", "reject_once")}, cancelled},
		{"only persistent", "read", "t", "", []any{always, option("never", "reject_always")}, cancelled},
		{"unknown allow", "read", "t", "", []any{option("later", "allow_later"), reject}, rejected},
		{"no choices", "read", "t", "", nil, cancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := newMockAgent(t, loadFixture(t, "claude"))
			startMock(t, m, Config{AutoAllow: true})
			params := m.permissionRequest()
			params["toolCall"] = map[string]any{"toolCallId": tc.id, "name": tc.name, "kind": tc.kind, "rawInput": map[string]string{"method": tc.method}}
			params["options"] = tc.options
			got := make(chan string, 1)
			request := func(m *mockAgent) {
				res, err := m.request(t.Context(), acp.ClientMethodSessionRequestPermission, params)
				if err != nil {
					got <- err.Error()
					return
				}
				got <- string(res)
			}
			go request(m)
			if res := receive(t, got); res != tc.want {
				t.Fatalf("agent got %s, want %s", res, tc.want)
			}
			if tc.want == allowed {
				return
			}

			m = newMockAgent(t, m.fix)
			s, rec := startMock(t, m, Config{AutoAnswer: func(Request, <-chan struct{}) (AutoAnswer, bool) {
				t.Error("consulted AutoAnswer about an ineligible request")
				return AutoAnswer{}, false
			}})
			go request(m)
			rec.waitInputs(t, 1)
			if r := s.State().Pending[0]; r.AutoAnswerable() {
				t.Errorf("Always allow available on %+v", r)
			}
			s.conn.cancelPending()
			if res := receive(t, got); res != cancelled {
				t.Errorf("agent got %s, want cancellation", res)
			}
		})
	}
}
