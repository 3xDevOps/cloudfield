package sshd

import (
	"context"

	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// dailyAddition refuses a call of the Assistant that uses what, an
// addition to method behind the server's assistant-actions option, while
// the option is off. A person's own call passes.
func (s *Server) dailyAddition(ctx context.Context, method, what string) *protocol.Error {
	if !fromAssistant(ctx) || s.cfg.AssistantActions {
		return nil
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: method + ": " + what + " needs the server option assistant-actions, which is off"}
}
