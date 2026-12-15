package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/3xDevOps/cloudfield/internal/domain"
	grants "github.com/3xDevOps/cloudfield/internal/grant"
	"github.com/3xDevOps/cloudfield/internal/protocol"
	"github.com/3xDevOps/cloudfield/internal/store"
)

// cardCall refuses a call of member's Assistant of a method a handler keeps
// to a card unless a card of member a person approved is running for
// exactly method and params. Only assistant.confirm from the member's own
// signed-in client approves a card. A person's own call passes.
func (s *Server) cardCall(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) *protocol.Error {
	if !fromAssistant(ctx) {
		return nil
	}
	refuse := &protocol.Error{Code: protocol.CodeDenied, Message: method + ": the Assistant runs this only from a card you approve in the Cloudfield app"}
	v := grants.VoucherOf(ctx)
	if v.Card == "" {
		return refuse
	}
	card, err := s.cfg.Store.AssistantCard(ctx, member, v.Card)
	if errors.Is(err, store.ErrNotFound) {
		return refuse
	}
	if err != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: method + ": read the approved card " + v.Card + ": " + err.Error()}
	}
	if card.State != protocol.AssistantCardRunning || card.Method != method || card.Params != string(params) {
		return refuse
	}
	return nil
}
