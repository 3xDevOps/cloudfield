package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/secretscreen"
)

// maxBranchBytes is the longest branch name run.launch takes.
const maxBranchBytes = 200

// Tool requests, as a launch card words a permission_prompts choice.
const (
	promptsAllowLine = "Always allow: Cloudfield answers this session's tool requests, and its subsessions', with allow once, without asking you"
	promptsAskLine   = "Ask me: tool requests in this session wait for you"
	promptsAllowNote = "This session will run tools without asking you."
)

func init() {
	dailyAdditions[protocol.MethodRunLaunch] = dailyAddition{
		used: func(params json.RawMessage) string {
			p, _ := protocol.DecodeParams[protocol.RunLaunchParams](params)
			return launchAddition(p)
		},
		shape: secretscreen.Shape{Params: protocol.RunLaunchParams{},
			Fields: []string{"run", "replayed", "skipped_fallback_accounts", "waiting", "limits", "limits_asked"}},
	}
	dailyFacts[protocol.MethodRunLaunch] = func(s *Server, ctx context.Context, params json.RawMessage) ([]protocol.DailyFact, *protocol.Error) {
		p, err := protocol.DecodeParams[protocol.RunLaunchParams](params)
		if err != nil {
			return nil, &protocol.Error{Code: protocol.CodeInvalidParams, Message: protocol.MethodRunLaunch + ": " + err.Error()}
		}
		n, rpcErr := s.launchNames(ctx)
		if rpcErr != nil {
			return nil, rpcErr
		}
		return n.fallbackFacts(p), nil
	}
}

// fallbackFacts pins the accounts launch p may fall back to: those it
// lists that are still yours or shared with you, else every account shared
// with you.
func (n launchNames) fallbackFacts(p protocol.RunLaunchParams) []protocol.DailyFact {
	if p.NoFallback {
		return []protocol.DailyFact{}
	}
	ids := slices.Sorted(slices.Values(n.shared))
	if len(p.FallbackAccountMemberIDs) > 0 {
		ids = slices.DeleteFunc(slices.Clone(p.FallbackAccountMemberIDs), func(id string) bool {
			_, ok := n.accounts[id]
			return !ok && id != n.member
		})
	}
	return []protocol.DailyFact{{Name: "fallback_accounts", Label: "Accounts it may fall back to", Value: cmp.Or(strings.Join(ids, ", "), "none")}}
}

// launchAddition names the first field of p only a launch made while
// assistant-actions is on may set, or is empty.
func launchAddition(p protocol.RunLaunchParams) string {
	switch {
	case p.PermissionPrompts != "":
		return "permission_prompts"
	case p.Branch != "":
		return "branch"
	}
	return ""
}

// summarizeDailyLaunch is a launch's card while assistant-actions is on:
// login, limits and cached_base stay a person's, effort must be one of the
// agent's levels, and a branch must fit. A launch naming branch or
// permission_prompts, which only its card passes, or naming extra
// repositories or a Linear issue, shows them whole with its effort and its
// whole task; a list no line holds whole is refused.
func (s *Server) summarizeDailyLaunch(ctx context.Context, req protocol.Request, c *protocol.AssistantConfirmation) *protocol.Error {
	p, err := protocol.DecodeParams[protocol.RunLaunchParams](req.Params)
	if err != nil || p.WorkspaceID == "" || p.Harness == "" {
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": workspace_id and harness are required"}
	}
	if p.Login != "" || p.Limits != nil || p.CachedBase != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: req.Method +
			": login, limits and cached_base are not accepted from the Assistant; launch from the dashboard or `cfd session` to set them"}
	}
	switch {
	case p.Branch != "" && strings.TrimSpace(p.Branch) == "":
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: req.Method + ": branch is blank; leave it out to let the session name its branch"}
	case len(p.Branch) > maxBranchBytes:
		return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: branch is %d bytes; a branch name takes at most %d bytes", req.Method, len(p.Branch), maxBranchBytes)}
	}
	cardOnly := p.Branch != "" || p.PermissionPrompts != ""
	agent := p.Harness
	if p.Effort != "" || cardOnly {
		var agents protocol.AgentListResult
		if rpcErr := s.call(ctx, protocol.MethodAgentList, protocol.AgentListParams{AccountMemberID: p.AccountMemberID}, &agents); rpcErr != nil {
			return rpcErr
		}
		i := slices.IndexFunc(agents.Agents, func(a protocol.AgentInfo) bool { return a.Name == p.Harness })
		if i < 0 {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: agent %s is not one aether_launch_options lists for this account", req.Method, p.Harness)}
		}
		a := agents.Agents[i]
		agent = cmp.Or(a.DisplayName, a.Name)
		if p.Effort != "" && !slices.Contains(a.EffortLevels, p.Effort) {
			return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: effort %s is not one of %s's levels: %s",
				req.Method, p.Effort, agent, strings.Join(a.EffortLevels, ", "))}
		}
	}
	if rpcErr := s.summarizeLaunch(ctx, req, c); rpcErr != nil || !cardOnly && len(p.ExtraWorkspaceIDs) == 0 && p.LinearIssueURL == "" {
		return rpcErr
	}
	head := strings.TrimSuffix(c.Summary, ": \""+firstLine(p.Task)+"\"")
	ws, rpcErr := s.workspaceName(ctx, p.WorkspaceID)
	if rpcErr != nil {
		return rpcErr
	}
	n, rpcErr := s.launchNames(ctx)
	if rpcErr != nil {
		return rpcErr
	}
	var repos []string
	if len(p.ExtraWorkspaceIDs) > 0 {
		repos = n.repos(p.ExtraWorkspaceIDs)
		head = strings.Replace(head, reposPrefix+named(repos), "", 1)
	}
	extra := ""
	var used []protocol.DailyLine
	if p.Model != "" {
		head = strings.Replace(head, ", model "+truncate(p.Model), "", 1)
		used = append(used, protocol.DailyLine{Label: "Model", Value: p.Model})
		extra += ", model " + p.Model
	}
	if fallback := n.fallbackLine(p); fallback.Value != "" {
		head = strings.Replace(head, n.options(p.FallbackAccountMemberIDs, false, nil, &protocol.AssistantConfirmation{OtherMember: true}), "", 1)
		used = append(used, fallback)
		extra += ", " + strings.ToLower(fallback.Label) + " " + strings.ReplaceAll(fallback.Value, "\n", ", ")
		if len(p.FallbackAccountMemberIDs) == 0 {
			owners := make([]string, len(n.shared))
			for i, id := range n.shared {
				owners[i] = cmp.Or(n.accounts[id], id)
			}
			c.OtherOwner = strings.Join(owners, ", ")
		}
	}
	lines := append([]protocol.DailyLine{{Label: "Launch", Value: strings.TrimPrefix(head, "Launch ")}}, used...)
	if len(repos) > 0 {
		lines = append(lines, protocol.DailyLine{Label: "Repositories", Value: strings.Join(repos, ", ")})
		extra += reposPrefix + strings.Join(repos, ", ")
	}
	if p.LinearIssueURL != "" {
		lines = append(lines, protocol.DailyLine{Label: "Linear issue", Value: p.LinearIssueURL})
		extra += ", Linear issue " + p.LinearIssueURL
	}
	if p.Effort != "" {
		lines = append(lines, protocol.DailyLine{Label: "Effort", Value: p.Effort})
	}
	if p.Branch != "" {
		lines = append(lines, protocol.DailyLine{Label: "Branch", Value: p.Branch})
		extra += fmt.Sprintf(", branch %q", p.Branch)
	}
	switch p.PermissionPrompts {
	case protocol.PermissionPromptsAllow:
		lines = append(lines, protocol.DailyLine{Label: "Tool requests", Value: promptsAllowLine})
		extra += ", tool requests always allowed"
	case protocol.PermissionPromptsAsk:
		lines = append(lines, protocol.DailyLine{Label: "Tool requests", Value: promptsAskLine})
		extra += ", tool requests ask you"
	}
	card := &protocol.DailyCard{Title: truncate("Launch " + agent + " in " + ws), Target: protocol.DailyTarget{Kind: protocol.DailyTargetWorkspace, ID: p.WorkspaceID, Label: truncate(ws)},
		Lines: lines, Facts: n.fallbackFacts(p), Confirm: "Launch"}
	if p.PermissionPrompts == protocol.PermissionPromptsAllow {
		card.Warning, card.Confirm = promptsAllowNote, "Launch with Always allow"
	}
	if p.Task != "" {
		card.Body = &protocol.DailyBody{Kind: protocol.DailyBodyText, Label: "Task", Text: p.Task}
	}
	if rpcErr := protocol.ValidateDailyCard(req.Method, card); rpcErr != nil {
		return rpcErr
	}
	c.Daily = card
	c.Summary = fmt.Sprintf("%s%s: \"%s\"", head, extra, firstLine(p.Task))
	return nil
}

// fallbackLine names, in order, every account launch p may fall back to,
// each with its member id, or is empty when it falls back to none.
func (n launchNames) fallbackLine(p protocol.RunLaunchParams) protocol.DailyLine {
	ids, label := p.FallbackAccountMemberIDs, "Falls back to"
	if len(ids) == 0 {
		ids, label = n.shared, "May fall back to"
	}
	if p.NoFallback || len(ids) == 0 {
		return protocol.DailyLine{}
	}
	accounts := make([]string, len(ids))
	for i, id := range ids {
		name := "your account"
		if id != n.member {
			name = AccountOf(cmp.Or(n.accounts[id], id))
		}
		accounts[i] = fmt.Sprintf("%s (%s)", name, id)
		if len(p.FallbackAccountMemberIDs) > 0 {
			accounts[i] = fmt.Sprintf("%d. %s", i+1, accounts[i])
		}
	}
	return protocol.DailyLine{Label: label, Value: strings.Join(accounts, "\n")}
}
