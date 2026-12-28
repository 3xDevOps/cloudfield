package ops

import (
	"strings"
	"testing"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// TestLinearReadsEachActionsMethod: each action of cloudfield_linear calls its
// one method with only the params that method takes, and returns the
// reply under untrusted, with titles clipped.
func TestLinearReadsEachActionsMethod(t *testing.T) {
	f := newFake(t)
	long := strings.Repeat("t", maxText+50)
	f.answers[protocol.MethodLinearStatus] = returns(protocol.LinearStatusResult{Connected: true, Organization: "Acme"})
	f.answers[protocol.MethodLinearTeams] = returns(protocol.LinearTeamsResult{Teams: []protocol.LinearTeam{{Key: "ENG", Name: "Engineering"}}})
	f.answers[protocol.MethodLinearIssues] = returns(protocol.LinearIssuesResult{Issues: []protocol.LinearIssue{{Identifier: "ENG-12", Title: long}}})
	f.answers[protocol.MethodLinearIssue] = returns(protocol.LinearIssue{Identifier: "ENG-12", Title: long})
	cs := accessSession(t, f.call)
	args := map[string]any{"team": "ENG", "query": "login", "identifier": "ENG-12"}
	for action, want := range map[string]struct{ method, params, result string }{
		"status": {protocol.MethodLinearStatus, `null`, "Acme"},
		"teams":  {protocol.MethodLinearTeams, `null`, "Engineering"},
		"issues": {protocol.MethodLinearIssues, `{"team":"ENG","query":"login"}`, "ENG-12"},
		"issue":  {protocol.MethodLinearIssue, `{"identifier":"ENG-12"}`, "ENG-12"},
	} {
		args["action"] = action
		_, out := run(t, cs, "cloudfield_linear", args)
		if got := called(f, want.method); len(got) != 1 || got[0].params != want.params {
			t.Errorf("%s called %s with %+v, want %s", action, want.method, got, want.params)
		}
		untrusted := jsonOf(t, out["untrusted"])
		if !strings.Contains(untrusted, want.result) || strings.Contains(untrusted, long) {
			t.Errorf("%s = %v, want %q under untrusted and titles clipped", action, out, want.result)
		}
	}
}
