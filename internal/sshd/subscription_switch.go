package sshd

import (
	"context"
	"encoding/json"

	"github.com/cloudfield-ai/cloudfield/internal/domain"
	"github.com/cloudfield-ai/cloudfield/internal/permissions"
	"github.com/cloudfield-ai/cloudfield/internal/protocol"
)

func init() {
	registerGuarded(protocol.MethodRunSubscriptionList, permissions.Steer, runTarget, (*Server).runSubscriptionList)
	registerGuarded(protocol.MethodRunSubscriptionSwitch, permissions.Steer, runTarget, (*Server).runSubscriptionSwitch)
}

func (s *Server) runSubscriptionList(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunIDParams](raw)
	if perr != nil {
		return nil, perr
	}
	choices, err := s.cfg.Runs.SubscriptionChoices(ctx, domain.RunID(p.RunID), member)
	if err != nil {
		return nil, acpError(err)
	}
	out := make([]protocol.RunSubscription, 0, len(choices))
	for _, choice := range choices {
		out = append(out, protocol.RunSubscription{
			AccountMemberID: string(choice.Account.Member),
			Login:           string(choice.Account.Login),
			Label:           choice.Label,
			Refusal:         choice.Refusal,
		})
	}
	return protocol.RunSubscriptionListResult{Subscriptions: out}, nil
}

func (s *Server) runSubscriptionSwitch(ctx context.Context, member domain.MemberID, raw json.RawMessage) (any, *protocol.Error) {
	p, perr := decodeParams[protocol.RunSubscriptionSwitchParams](raw)
	if perr != nil {
		return nil, perr
	}
	if fromAssistant(ctx) {
		return nil, &protocol.Error{Code: protocol.CodeDenied, Message: "switch subscriptions from the session menu"}
	}
	if p.AccountMemberID == "" {
		return nil, invalidParams("account_member_id is required")
	}
	account, perr := s.launchAccount(ctx, member, p.AccountMemberID)
	if perr != nil {
		return nil, perr
	}
	target := domain.Account{Member: account, Login: domain.LoginID(p.Login)}
	if !target.Login.Added() {
		target.Login = ""
	}
	id := domain.RunID(p.RunID)
	err := s.cfg.Runs.SwitchSubscription(ctx, id, member, target, func(begin func() error) error {
		return s.admitControl(ctx, member, id, p.ACPLease, begin)
	})
	return s.switchResult(ctx, member, id, err)
}
