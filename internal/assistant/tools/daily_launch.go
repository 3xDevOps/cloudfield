package tools

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// maxBranchBytes is the longest branch name run.launch takes.
const maxBranchBytes = 200

// Tool requests, as a launch card words a permission_prompts choice.
const (
	promptsAllowLine = "Always allow: Cloudfield answers this session's tool requests, and its subsessions', with allow once, without asking you"
	promptsAskLine   = "Ask me: tool requests in this session wait for you"
	promptsAllowNote = "This session will run tools without asking you."
)

// summarizeDailyLaunch is a launch's card while assistant-actions is on:
// login, limits and cached_base stay a person's, effort must be one of the
// agent's levels, and a branch must fit. A launch naming branch or
// permission_prompts, which only its card passes, shows them whole with
// its effort and its whole task.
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
		if i := slices.IndexFunc(agents.Agents, func(a protocol.AgentInfo) bool { return a.Name == p.Harness }); i >= 0 {
			a := agents.Agents[i]
			agent = cmp.Or(a.DisplayName, a.Name)
			if p.Effort != "" && !slices.Contains(a.EffortLevels, p.Effort) {
				return &protocol.Error{Code: protocol.CodeInvalidParams, Message: fmt.Sprintf("%s: effort %s is not one of %s's levels: %s",
					req.Method, p.Effort, agent, strings.Join(a.EffortLevels, ", "))}
			}
		}
	}
	if rpcErr := s.summarizeLaunch(ctx, req, c); rpcErr != nil || !cardOnly {
		return rpcErr
	}
	head := strings.TrimSuffix(c.Summary, ": \""+firstLine(p.Task)+"\"")
	ws, rpcErr := s.workspaceName(ctx, p.WorkspaceID)
	if rpcErr != nil {
		return rpcErr
	}
	lines := []protocol.DailyLine{{Label: "Launch", Value: head}}
	extra := ""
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
		Lines: lines, Facts: []protocol.DailyFact{}, Confirm: "Launch"}
	if p.PermissionPrompts == protocol.PermissionPromptsAllow {
		card.Warning = promptsAllowNote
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
