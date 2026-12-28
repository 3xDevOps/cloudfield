package assistant

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

// privateReadReason is the card's reason for a call from a conversation
// that read a private note.
const privateReadReason = "This conversation has read a private note, so I ask before I send anything."

// privateReadGate turns a call that a grant, an approval rule or
// auto-approval could pass into a card when the member's conversation has
// read a private note: nothing passes it without the member. A refusal,
// and a decision that already reaches the member, are left as they are.
// Every confirmed call counts as carrying free text outside memory. A call
// that is not refused is first marked ConnectorHidden when it shows what
// a connector must not see.
func (s *Service) privateReadGate(ctx context.Context, m *member, c *protocol.AssistantConfirmation, d grant.Decision) grant.Decision {
	if d.Kind == grant.Refuse || s.cfg.MemoryNeverOn {
		return d
	}
	hidden, err := s.hiddenFromConnector(ctx, m.id, Card{AssistantConfirmation: *c}.shownValues())
	if err != nil {
		slog.Warn("assistant: no memory mark or words, so a connector is not shown the card", "member", m.id, "method", c.Method, "error", err)
		hidden = true
	}
	c.ConnectorHidden = hidden
	// The mark is set only while the switch is on and keeps holding after
	// it is switched off.
	if d.Kind != grant.Pass && d.Kind != grant.Rules {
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

// hiddenFromConnector reports whether a card showing text is one no
// connector sees: the member's conversation has read their memory or a
// private note, or text holds a rule's words or a title the index lists.
func (s *Service) hiddenFromConnector(ctx context.Context, member domain.MemberID, text string) (bool, error) {
	read, err := s.cfg.Store.MemoryRead(ctx, member)
	if err != nil {
		return false, fmt.Errorf("read the memory mark: %w", err)
	}
	private, err := s.cfg.Store.PrivateRead(ctx, member)
	if err != nil {
		return false, fmt.Errorf("read the private mark: %w", err)
	}
	if read || private {
		return true, nil
	}
	words, err := s.memoryWords(ctx, member)
	if err != nil {
		return false, err
	}
	return showsAny(words, text), nil
}
