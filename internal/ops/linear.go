package ops

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

type linearInput struct {
	Action     string `json:"action"`
	Team       string `json:"team,omitempty" jsonschema:"issues: a team key, such as ENG"`
	Query      string `json:"query,omitempty" jsonschema:"issues: words in the title"`
	Identifier string `json:"identifier,omitempty" jsonschema:"issue: such as ENG-12"`
}

var linearOps = []Op{
	opOf("cloudfield_linear", "Read Linear", "", true, "",
		"Use this when the user asks about their Linear work, read with their own key: status (their connection), teams, "+
			"issues (open ones assigned to them, at most 50), issue (one by identifier)."+untrustedRule, readLinear).
		enum("action", "status", "teams", "issues", "issue").
		offer(TierRead).behindAccess().
		calling(protocol.MethodLinearStatus, protocol.MethodLinearTeams, protocol.MethodLinearIssues, protocol.MethodLinearIssue),
}

func readLinear(ctx context.Context, c calls, in linearInput) (string, any, error) {
	var res any
	var err error
	switch in.Action {
	case "status":
		var status protocol.LinearStatusResult
		err = c.read(ctx, protocol.MethodLinearStatus, nil, &status)
		res = status
	case "teams":
		var teams protocol.LinearTeamsResult
		err = c.read(ctx, protocol.MethodLinearTeams, nil, &teams)
		res = teams
	case "issues":
		var issues protocol.LinearIssuesResult
		err = c.read(ctx, protocol.MethodLinearIssues, protocol.LinearIssuesParams{Team: in.Team, Query: in.Query}, &issues)
		for i := range issues.Issues {
			issues.Issues[i].Title = clip(issues.Issues[i].Title, maxText)
		}
		res = issues
	case "issue":
		var issue protocol.LinearIssue
		err = c.read(ctx, protocol.MethodLinearIssue, protocol.LinearIssueParams{Identifier: in.Identifier}, &issue)
		issue.Title = clip(issue.Title, maxText)
		res = issue
	}
	if err != nil {
		return "", nil, err
	}
	return "", map[string]any{"action": in.Action, "untrusted": res}, nil
}
