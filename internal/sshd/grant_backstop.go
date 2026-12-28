package sshd

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	grants "github.com/cloudfield-ai/cloudfield/internal/grant"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
	"github.com/cloudfield-ai/cloudfield/internal/store"
)

// grantBackstop refuses a call of member's Assistant that changes state
// when no running turn vouches for it and no card a person approved names
// it, once member uses grants: the approver parks such a call, so one that
// gets here skipped it. A store that keeps no grants has no such member.
func (s *Server) grantBackstop(ctx context.Context, member domain.MemberID, method string, params json.RawMessage) *protocol.Error {
	if !fromAssistant(ctx) || !grants.Acts(method) {
		return nil
	}
	v := grants.VoucherOf(ctx)
	if v.Turn != "" {
		return nil
	}
	st, ok := s.cfg.Store.(grants.Store)
	if !ok {
		return nil
	}
	var cardErr error
	if v.Card != "" {
		card, err := s.cfg.Store.AssistantCard(ctx, member, v.Card)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			cardErr = err
		}
		if err == nil && card.State == protocol.AssistantCardRunning && card.Method == method && card.Params == string(params) {
			return nil
		}
	}
	d := &grants.Decider{Store: st, Scopes: ConnectorScopes, QuestionScopes: QuestionAnswerScopes, Now: time.Now, Actions: s.cfg.AssistantActions}
	decision, err := d.Decide(ctx, grants.Call{Member: member, Method: method, Params: params})
	if err != nil {
		slog.Warn("sshd: no grant decision for an Assistant call no turn vouches for", "member", member, "method", method, "error", err)
	}
	if decision.Kind != grants.Park && decision.Kind != grants.Refuse {
		return nil
	}
	if cardErr != nil {
		return &protocol.Error{Code: protocol.CodeInternal, Message: method + " was not run: read the approved card " + v.Card + ": " + cardErr.Error()}
	}
	return &protocol.Error{Code: protocol.CodeDenied, Message: method + " was not run: " + decision.Reason}
}
