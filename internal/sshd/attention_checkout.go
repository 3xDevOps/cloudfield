package sshd

import (
	"context"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// checkoutRefused is the refusal of run's checkout that stops its diff, as
// its record carries it, since the time the store keeps; nil while none
// does.
func (s *Server) checkoutRefused(ctx context.Context, run domain.RunID) *protocol.RunCheckoutRefused {
	refused, ok, err := s.cfg.Store.CheckoutRefusal(ctx, run)
	if err != nil {
		slog.Warn("sshd: read a session's checkout refusal", "run", run, "error", err)
	}
	if !ok {
		return nil
	}
	return &protocol.RunCheckoutRefused{Since: since(&refused.Since), Error: refused.Error, Reported: refused.Reported}
}
