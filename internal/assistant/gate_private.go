package assistant

import (
	"context"
	"log/slog"

	"github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
)

// privateReadReason is the card's reason for a call from a conversation
// that read a private note.
const privateReadReason = "This conversation has read a private note, so I ask before I send anything."

// privateReadGate turns a call that a grant, an approval rule or
// auto-approval could pass into a card when the member's conversation has
// read a private note: nothing passes it without the member. A refusal,
// and a decision that already reaches the member, are left as they are.
// Every confirmed call counts as carrying free text outside memory.
func (s *Service) privateReadGate(ctx context.Context, m *member, c *protocol.AssistantConfirmation, d grant.Decision) grant.Decision {
	if !s.cfg.Memory || (d.Kind != grant.Pass && d.Kind != grant.Rules) {
		return d
	}
	marked, err := s.cfg.Store.PrivateRead(ctx, m.id)
	if err != nil {
		slog.Warn("assistant: no private-read mark, so the call asks", "member", m.id, "method", c.Method, "error", err)
		marked = true
	}
	if !marked {
		return d
	}
	c.PrivateRead = privateReadReason
	return grant.Decision{Kind: grant.CardOnly, Reason: "this conversation has read a private note"}
}
