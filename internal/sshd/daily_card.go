package sshd

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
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

// dailyCardOf is the card a call of member's Assistant runs from when a
// person approved it as a daily card: running for exactly method and
// params, with a daily payload. A person's own call, and a call from any
// other card, has none.
func (s *Server) dailyCardOf(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) string {
	v := grants.VoucherOf(ctx)
	if !fromAssistant(ctx) || v.Card == "" {
		return ""
	}
	row, err := s.cfg.Store.AssistantCard(ctx, member, v.Card)
	if err != nil || row.State != protocol.AssistantCardRunning || row.Method != method || row.Params != string(params) {
		return ""
	}
	var shown struct {
		Daily *protocol.DailyCard `json:"daily"`
	}
	if json.Unmarshal([]byte(row.Card), &shown) != nil || shown.Daily == nil {
		return ""
	}
	return row.ID
}
