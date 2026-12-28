package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// assistantActions reports whether the server's assistant-actions option is on.
func (s *Server) assistantActions() bool { return s.cfg.AssistantActions }

// launchAdditions refuses the Assistant a launch naming permission_prompts
// or branch while assistant-actions is off.
func (s *Server) launchAdditions(ctx context.Context, p protocol.RunLaunchParams) *protocol.Error {
	for _, f := range []struct{ name, value string }{{"permission_prompts", p.PermissionPrompts}, {"branch", p.Branch}} {
		if f.value == "" {
			continue
		}
		if perr := s.dailyAddition(ctx, protocol.MethodRunLaunch, f.name); perr != nil {
			return perr
		}
	}
	return nil
}

// assistantLaunchCard refuses an Assistant launch while assistant-actions
// is on that names login, limits or cached_base, which stay a person's, or
// that names permission_prompts or branch without the running card a person
// approved for exactly this launch.
func (s *Server) assistantLaunchCard(ctx context.Context, member domain.MemberID, raw json.RawMessage, p protocol.RunLaunchParams) *protocol.Error {
	const method = protocol.MethodRunLaunch
	if p.Login != "" || p.Limits != nil || p.CachedBase != "" {
		return &protocol.Error{Code: protocol.CodeDenied, Message: method +
			": login, limits and cached_base are not accepted from the Assistant; launch from the dashboard or `cfd session` to set them"}
	}
	field := "branch"
	switch {
	case p.PermissionPrompts != "":
		field = "permission_prompts " + p.PermissionPrompts
	case p.Branch == "":
		return nil
	}
	if perr := s.cardCall(ctx, member, method, raw); perr != nil {
		if perr.Code != protocol.CodeDenied {
			return perr
		}
		return &protocol.Error{Code: protocol.CodeDenied, Message: method + " with " + field +
			" runs only from a card you approve; no rule, grant or auto-approval passes it"}
	}
	return nil
}
