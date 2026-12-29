package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
	"github.com/cloudfield-ai/cloudfield/internal/version"
)

// dailyDrawn refuses an approval of member's card id when the card has a
// daily payload and p does not carry that payload's digest: the client
// that sent it did not draw the card the server stored.
func (s *Server) dailyDrawn(ctx context.Context, member domain.MemberID, p protocol.AssistantConfirmParams) *protocol.Error {
	if !p.Approve {
		return nil
	}
	row, err := s.cfg.Store.AssistantCard(ctx, member, p.ConfirmationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: "read card " + p.ConfirmationID + ": " + err.Error()}
	}
	var c protocol.AssistantConfirmation
	if err = json.Unmarshal([]byte(row.Card), &c); err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: "decode card " + p.ConfirmationID + ": " + err.Error()}
	}
	switch {
	case c.Daily == nil:
		return nil
	case p.DailyDigest == "":
		return invalidParams("card " + p.ConfirmationID + " shows its whole input only in Cloudfield " + version.Version +
			" or later: update this app, then approve the card there")
	case p.DailyDigest != protocol.DailyDigest(c.Daily):
		return &protocol.Error{Code: protocol.CodeConflict, Message: "card " + p.ConfirmationID +
			" is not the card this app drew: open it again and approve what it shows"}
	}
	return nil
}
