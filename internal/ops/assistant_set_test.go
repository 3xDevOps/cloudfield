package ops

import (
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func TestAssistantSetOffersOnlyItsMethods(t *testing.T) {
	f := newFake(t)
	methods := []string{protocol.MethodMemorySearch, protocol.MethodMemoryShow}
	cs := assistantSetSession(t, f, methods)
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got, want []string
	for _, tool := range res.Tools {
		got = append(got, tool.Name)
	}
	for _, o := range Ops {
		if o.Tier != TierNone && o.Switch == "" && !slices.ContainsFunc(o.Methods, func(m string) bool { return !slices.Contains(methods, m) }) {
			want = append(want, o.Name)
		}
	}
	slices.Sort(got)
	slices.Sort(want)
	if len(want) == 0 || !slices.Equal(got, want) {
		t.Fatalf("tools = %v, want the ops that call only %v: %v", got, methods, want)
	}
}

func assistantSetSession(t *testing.T, f *fakeServer, methods []string) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	RegisterAssistantSet(srv, f.call, methods, false, func(string) bool { return false })
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// In a turn the Assistant started on its own, cloudfield_answer and
// cloudfield_decide_approval send a pick's reason to the tool socket, and
// cloudfield_answer sends a pick on a version-one in-person question there
// too. In a conversation, and on a connector, neither tool takes a reason
// and an in-person question stays the person's.
func TestATurnTheAssistantStartedSendsAPicksReason(t *testing.T) {
	inPerson := &protocol.AttentionQuestion{ID: "q-1", Version: 1, Text: "Tag v1.2?", Source: "ask", State: protocol.QuestionOpen, InPerson: true,
		Options: []protocol.CoordQuestionOption{{ID: "tag", Label: "Tag"}, {ID: "wait", Label: "Wait"}}}
	later := *inPerson
	later.ID, later.Version = "q-2", 2
	f := newFake(t)
	f.answers[protocol.MethodAttentionList] = returns(protocol.AttentionListResult{Items: []protocol.AttentionItem{
		{Kind: protocol.AttentionKindAsk, RunID: "run-1", WorkspaceID: "ws-1", Question: inPerson},
		{Kind: protocol.AttentionKindAsk, RunID: "run-2", WorkspaceID: "ws-1", Question: &later},
		{Kind: protocol.AttentionKindQuestion, RunID: "run-3", Request: &protocol.AttentionRequest{ID: "req-3", Options: []protocol.AttentionOption{{ID: "accept"}}}},
		{Kind: protocol.AttentionKindPermission, RunID: "run-4", Request: &protocol.AttentionRequest{ID: "req-4", Title: "Run make", ToolKind: "execute",
			Options: []protocol.AttentionOption{{ID: "once", Kind: "allow_once"}, {ID: "no", Kind: "reject_once"}}}},
	}})
	f.answers[protocol.MethodQuestionAnswer] = returns(protocol.QuestionAnswerResult{State: protocol.QuestionAnswered})
	f.answers[protocol.MethodRunInputRespond] = returns(protocol.RunInputRespondResult{Status: protocol.RunInputRespondAnswered})
	methods := []string{protocol.MethodAttentionList, protocol.MethodServerInfo, protocol.MethodRunGet, protocol.MethodRunRoomList,
		protocol.MethodRunRoomPost, protocol.MethodQuestionAnswer, protocol.MethodRunInputRespond}
	turn := assistantSetSession(t, f, methods)
	for _, tc := range []struct {
		tool   string
		args   map[string]any
		method string
		params string
	}{
		{"cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "tag", "reason": "the release notes are ready"},
			protocol.MethodQuestionAnswer, `{"idempotency_key":"connector-answer-q-1-v0","option_id":"tag","question_id":"q-1","reason":"the release notes are ready","run_id":"run-1"}`},
		{"cloudfield_answer", map[string]any{"run_id": "run-3", "answer_id": "req-3", "option_id": "accept", "reason": "it asked for this"},
			protocol.MethodRunInputRespond, `{"option_id":"accept","reason":"it asked for this","request_id":"req-3","run_id":"run-3"}`},
		{"cloudfield_decide_approval", map[string]any{"run_id": "run-4", "answer_id": "req-4", "decision": "allow", "action": "Run make", "reason": "make only builds"},
			protocol.MethodRunInputRespond, `{"option_id":"once","reason":"make only builds","request_id":"req-4","run_id":"run-4"}`},
	} {
		f.calls = nil
		run(t, turn, tc.tool, tc.args)
		if got := f.acted(); got.method != tc.method || got.params != tc.params {
			t.Fatalf("%s %v called %s %s, want %s %s", tc.tool, tc.args, got.method, got.params, tc.method, tc.params)
		}
	}
	f.calls = nil
	if text, _, failed := try(t, turn, "cloudfield_answer", map[string]any{"run_id": "run-2", "answer_id": "q-2", "option_id": "tag"}); !failed ||
		!strings.HasPrefix(text, "question q-2 has pictures, a group or the in-person mark, so only a person answers it") {
		t.Fatalf("cloudfield_answer to an in-person question past version 1 = %q, want it refused", text)
	}
	for _, c := range f.calls {
		if c.method == protocol.MethodQuestionAnswer {
			t.Fatalf("a refused answer called %s %s", c.method, c.params)
		}
	}

	for name, cs := range map[string]*mcp.ClientSession{"conversation": assistantSession(t, f.call), "connector": connectorSession(t, f, ScopeWrite, ScopeControl)} {
		tools, err := cs.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tool := range tools.Tools {
			if tool.Name != "cloudfield_answer" && tool.Name != "cloudfield_decide_approval" {
				continue
			}
			if props := tool.InputSchema.(map[string]any)["properties"].(map[string]any); props["reason"] != nil {
				t.Fatalf("%s: %s offers reason", name, tool.Name)
			}
		}
		f.calls = nil
		text, _, failed := try(t, cs, "cloudfield_answer", map[string]any{"run_id": "run-3", "answer_id": "req-3", "option_id": "accept", "reason": "why"})
		if !failed || !strings.HasPrefix(text, `unknown argument "reason"`) {
			t.Fatalf("%s: cloudfield_answer with a reason = %q, want it refused", name, text)
		}
		text, _, failed = try(t, cs, "cloudfield_answer", map[string]any{"run_id": "run-1", "answer_id": "q-1", "option_id": "tag"})
		if !failed || !strings.HasPrefix(text, "question q-1 has pictures, a group or the in-person mark, so only a person answers it") {
			t.Fatalf("%s: cloudfield_answer to an in-person question = %q, want it refused", name, text)
		}
		for _, c := range f.calls {
			if c.method == protocol.MethodQuestionAnswer || c.method == protocol.MethodRunInputRespond {
				t.Fatalf("%s: a refused answer called %s %s", name, c.method, c.params)
			}
		}
	}
}

// A turn the Assistant started on its own is offered no op behind
// assistant-actions or assistant-memory and no field behind assistant-actions,
// whatever methods it names and switches are on.
func TestAssistantSetOffersNothingBehindActionsOrMemory(t *testing.T) {
	f := newFake(t)
	var methods []string
	for _, o := range Ops {
		methods = append(methods, o.Methods...)
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "cloudfield", Version: "v0"}, nil)
	RegisterAssistantSet(srv, f.call, methods, true, func(string) bool { return true })
	st, ct := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var fields int
	for _, tool := range res.Tools {
		i := slices.IndexFunc(Ops, func(o Op) bool { return o.Name == tool.Name })
		if i < 0 {
			t.Fatalf("%s is not an op", tool.Name)
		}
		if Ops[i].Daily {
			t.Errorf("%s is behind assistant-actions", tool.Name)
		}
		if Ops[i].Switch == SwitchMemory {
			t.Errorf("%s is behind assistant-memory", tool.Name)
		}
		props, _ := tool.InputSchema.(map[string]any)["properties"].(map[string]any)
		for _, field := range Ops[i].dailyFields {
			fields++
			if props[field] != nil {
				t.Errorf("%s offers %s, which is behind assistant-actions", tool.Name, field)
			}
		}
	}
	if fields == 0 {
		t.Fatal("no listed op has a field behind assistant-actions")
	}
}
