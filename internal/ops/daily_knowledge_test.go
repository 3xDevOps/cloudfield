package ops

import (
	"fmt"
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestTeamKnowledgeActionsCallTheirMethod: each action of the registered
// cloudfield_team_knowledge tool calls its method with its params, and only it;
// a read's items come back under untrusted.
func TestTeamKnowledgeActionsCallTheirMethod(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		method string
		params string
	}{
		{map[string]any{"action": "list", "workspace_id": "ws-1", "type": "rule", "directive": true}, protocol.MethodDailyKnowledgeRead,
			`{"action":"list","workspace_id":"ws-1","type":"rule","directive":true}`},
		{map[string]any{"action": "search", "workspace_id": "ws-1", "words": "tests"}, protocol.MethodDailyKnowledgeRead,
			`{"action":"search","workspace_id":"ws-1","words":"tests"}`},
		{map[string]any{"action": "show", "workspace_id": "ws-1", "id": "k-1"}, protocol.MethodDailyKnowledgeRead,
			`{"action":"show","workspace_id":"ws-1","id":"k-1"}`},
		{map[string]any{"action": "propose", "workspace_id": "ws-1", "text": "Run the tests.", "scope": "path", "scope_ref": "web/**"},
			protocol.MethodDailyKnowledgePropose, `{"workspace_id":"ws-1","type":"rule","text":"Run the tests.","scope":"path","scope_ref":"web/**"}`},
		{map[string]any{"action": "propose", "workspace_id": "ws-1", "text": "Freeze merges.", "directive": true, "expires_at": "2026-12-15T18:00:00Z"},
			protocol.MethodDailyKnowledgePropose, `{"workspace_id":"ws-1","type":"rule","text":"Freeze merges.","directive":true,"expires_at":"2026-12-15T18:00:00Z"}`},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyKnowledgeRead] = returns(protocol.DailyKnowledgeReadResult{Items: []protocol.KnowledgeItem{{ID: "k-1", Body: "Run the tests."}}})
		f.answers[protocol.MethodDailyKnowledgePropose] = returns(protocol.KnowledgeItemResult{Item: protocol.KnowledgeItem{ID: "k-2", State: "proposed"}})
		_, out := run(t, sessionControlTools(t, f), "cloudfield_team_knowledge", tc.args)
		if len(f.calls) != 1 || f.calls[0].method != tc.method || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want only %s %s", tc.args, f.calls, tc.method, tc.params)
		}
		if tc.method == protocol.MethodDailyKnowledgeRead && !strings.Contains(fmt.Sprint(out["untrusted"]), "id:k-1") {
			t.Errorf("%v = %v, want the items under untrusted", tc.args, out)
		}
	}
}

// TestTeamKnowledgeToolRefusesRevisionsAndNonRules: propose forwards the id
// and type it is given, so the server refuses a revision and a non-rule;
// the type is rule only when none is given.
func TestTeamKnowledgeToolRefusesRevisionsAndNonRules(t *testing.T) {
	for _, tc := range []struct {
		args   map[string]any
		params string
	}{
		{map[string]any{"action": "propose", "workspace_id": "ws-1", "id": "k-1", "text": "Run all the tests."},
			`{"workspace_id":"ws-1","id":"k-1","type":"rule","text":"Run all the tests."}`},
		{map[string]any{"action": "propose", "workspace_id": "ws-1", "type": "lesson", "text": "Flaky on Fridays."},
			`{"workspace_id":"ws-1","type":"lesson","text":"Flaky on Fridays."}`},
	} {
		f := newFake(t)
		f.answers[protocol.MethodDailyKnowledgePropose] = returns(protocol.KnowledgeItemResult{})
		run(t, sessionControlTools(t, f), "cloudfield_team_knowledge", tc.args)
		if len(f.calls) != 1 || f.calls[0].params != tc.params {
			t.Errorf("%v called %+v, want %s", tc.args, f.calls, tc.params)
		}
	}
}

func TestTeamKnowledgeToolBytes(t *testing.T) {
	n := dailyToolBytes(t, "cloudfield_team_knowledge")
	t.Logf("cloudfield_team_knowledge: %d bytes", n)
	if n > 850 {
		t.Errorf("cloudfield_team_knowledge is %d bytes, want at most 850", n)
	}
}
